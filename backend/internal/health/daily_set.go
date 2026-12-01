package health

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"yihe-care/internal/db"
	"yihe-care/internal/observability"
	"yihe-care/internal/securestore"
)

func computeDailySetBatch(ctx context.Context, pool *db.Database, oldID int64, ids []string, box *securestore.Box) ([]dailyPublication, bool, error) {
	tx, err := pool.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback()
	var clock ownerClock
	err = tx.QueryRowContext(ctx, "SELECT revision,range_end FROM health_owner_clock WHERE old_id=?", oldID).Scan(&clock.revision, &clock.rangeEnd)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, true, nil
	}
	if err != nil {
		return nil, false, err
	}
	if clock.revision < 0 || clock.rangeEnd < clock.revision || clock.rangeEnd > maxSafeRevision {
		return nil, false, fmt.Errorf("health revision exceeds safe cursor range")
	}
	rows, err := readDailyBatchRows(ctx, tx, ids, false)
	if err != nil {
		return nil, false, err
	}
	results := make([]dailyPublication, 0, len(rows))
	for _, item := range rows {
		id, row := item.id, item.row
		if row.key.OldID != oldID {
			return nil, true, nil
		}
		if !row.dirty && row.previousRevision == clock.revision {
			continue
		}
		if _, err = row.previous.OpenDailyResult(box, id, row.previousRevision); err != nil {
			return nil, false, err
		}
		stored, message, err := computeDaily(ctx, tx, id, row.key, clock.revision, box)
		if err != nil {
			return nil, false, err
		}
		results = append(results, dailyPublication{id, dailyComputation{row.key, clock.revision, stored, message}})
	}
	if err = tx.Commit(); err != nil {
		return nil, false, err
	}
	return results, false, nil
}

type dailyBatchRow struct {
	id  string
	row dailyRefreshRow
}

// Queries are bounded to four keys. Cache SQL shapes instead of rebuilding
// them while the owner lock is held.
type dailySetSQL struct {
	read, lock, update string
}

var dailySetQueries = func() [DailyRefreshBatchLimit + 1]dailySetSQL {
	var queries [DailyRefreshBatchLimit + 1]dailySetSQL
	for n := 1; n <= DailyRefreshBatchLimit; n++ {
		in := "(" + strings.TrimSuffix(strings.Repeat("?,", n), ",") + ")"
		read := strings.Replace(dailyCacheSelectSQL, "SELECT ", "SELECT cache_key,", 1)
		read = strings.Replace(read, "cache_key=?", "cache_key IN "+in+" ORDER BY cache_key", 1)
		branch := strings.Repeat(" WHEN ? THEN ? ", n)
		jsonBranch := strings.Repeat(" WHEN ? THEN CAST(? AS JSON) ", n)
		update := "UPDATE metric_daily SET result=CASE cache_key" + jsonBranch + "END,result_cipher=CASE cache_key" + branch + "END,error_text=CASE cache_key" + branch + "END,computed_revision=?,dirty=false,updated_at=CURRENT_TIMESTAMP(6) WHERE cache_key IN " + in + " AND old_id=?"
		queries[n] = dailySetSQL{read, read + " FOR UPDATE", update}
	}
	return queries
}()

func readDailyBatchRows(ctx context.Context, tx *sql.Tx, ids []string, lock bool) ([]dailyBatchRow, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	query := dailySetQueries[len(ids)].read
	if lock {
		query = dailySetQueries[len(ids)].lock
	}
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]dailyBatchRow, 0, len(ids))
	for rows.Next() {
		var item dailyBatchRow
		r := &item.row
		k := &r.key
		if err = rows.Scan(&item.id, &k.OldID, &k.Source, &k.SourceDevice, &k.Metric, &k.Semantics, &k.Day, &k.OffsetMinutes, &r.dirty, &r.previousRevision, &r.previous.Cipher); err != nil {
			return nil, err
		}
		// SQL character comparisons may be less strict than Go byte equality.
		found := false
		for _, id := range ids {
			if id == item.id {
				found = true
				break
			}
		}
		if !found {
			return nil, fmt.Errorf("daily cache key mismatch")
		}
		result = append(result, item)
	}
	return result, rows.Err()
}

func publishDailySetBatch(ctx context.Context, pool *db.Database, oldID int64, results []dailyPublication, box *securestore.Box) (bool, error) {
	if len(results) == 0 {
		return true, nil
	}
	ids := make([]string, len(results))
	for i, item := range results {
		ids[i] = item.id
	}
	tx, err := pool.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return false, err
	}
	trace := observability.TransactionTraceFrom(ctx)
	var hold time.Time
	defer func() {
		tx.Rollback()
		if !hold.IsZero() {
			trace.End("daily_owner_hold", hold)
		}
	}()
	revision, err := LockOwner(ctx, tx, oldID)
	if err != nil {
		return false, err
	}
	hold = trace.Start()
	for _, item := range results {
		if item.result.revision != revision || item.result.key.OldID != oldID {
			return false, nil
		}
	}
	rows, err := readDailyBatchRows(ctx, tx, ids, true)
	if err != nil {
		return false, err
	}
	var changed [DailyRefreshBatchLimit]*dailyPublication
	n := 0
	for _, item := range rows {
		var result *dailyPublication
		for i := range results {
			if results[i].id == item.id {
				result = &results[i]
				break
			}
		}
		row := item.row
		if result == nil || row.key != result.result.key {
			return false, nil
		}
		if !row.dirty && row.previousRevision == revision {
			continue
		}
		if _, err = row.previous.OpenDailyResult(box, item.id, row.previousRevision); err != nil {
			return false, err
		}
		changed[n] = result
		n++
	}
	if n == 0 {
		return true, nil
	}
	args := make([]any, 0, 7*n+2)
	for _, item := range changed[:n] {
		args = append(args, item.id, item.result.stored.jsonArgument())
	}
	for _, item := range changed[:n] {
		args = append(args, item.id, item.result.stored.Cipher)
	}
	for _, item := range changed[:n] {
		args = append(args, item.id, item.result.message)
	}
	args = append(args, revision)
	for _, item := range changed[:n] {
		args = append(args, item.id)
	}
	args = append(args, oldID)
	written, err := tx.ExecContext(ctx, dailySetQueries[n].update, args...)
	if err != nil {
		return false, err
	}
	affected, err := written.RowsAffected()
	if err != nil {
		return false, err
	}
	if affected != int64(n) {
		return false, fmt.Errorf("daily batch publication row count mismatch")
	}
	return true, tx.Commit()
}
