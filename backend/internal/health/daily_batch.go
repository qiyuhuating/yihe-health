package health

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"time"

	"yihe-care/internal/db"
	"yihe-care/internal/observability"
	"yihe-care/internal/securestore"
)

// Limit the number of publications under one owner lock. Expensive sample
// decoding stays in a shared, nonlocking repeatable-read snapshot.
const DailyRefreshBatchLimit = 4

type dailyPublication struct {
	id     string
	result dailyComputation
}

// RefreshDailyBatch is for the background dirty queue, not a new API
// authorization boundary. Stale snapshots fall back to individual refreshes
// so a hot owner cannot force an unbounded locked batch computation.
func RefreshDailyBatch(ctx context.Context, pool *db.Database, oldID int64, ids []string, box *securestore.Box) error {
	if len(ids) == 0 {
		return nil
	}
	if len(ids) > DailyRefreshBatchLimit || oldID < 1 {
		return fmt.Errorf("invalid daily refresh batch")
	}
	for i, id := range ids {
		for _, previous := range ids[:i] {
			if previous == id {
				return fmt.Errorf("duplicate daily refresh key")
			}
		}
	}
	if len(ids) == 1 {
		return RefreshDaily(ctx, pool, ids[0], box)
	}
	compute, publish := computeDailyBatch, publishDailyBatch
	if enabled, _ := ctx.Value(dailySetSQLKey{}).(bool); enabled {
		compute, publish = computeDailySetBatch, publishDailySetBatch
	}
	results, fallback, err := compute(ctx, pool, oldID, ids, box)
	if err != nil {
		return err
	}
	if !fallback {
		if len(results) == 0 {
			return nil
		}
		done, err := publish(ctx, pool, oldID, results, box)
		if err != nil || done {
			return err
		}
	}
	for _, id := range ids {
		if err := RefreshDaily(ctx, pool, id, box); err != nil {
			return err
		}
	}
	return nil
}

// Explicit experiment only. Production scheduling leaves this unset.
type dailySetSQLKey struct{}

func WithExperimentalDailySetSQL(ctx context.Context) context.Context {
	return context.WithValue(ctx, dailySetSQLKey{}, true)
}

func computeDailyBatch(ctx context.Context, pool *db.Database, oldID int64, ids []string, box *securestore.Box) ([]dailyPublication, bool, error) {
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
	results := make([]dailyPublication, 0, len(ids))
	for _, id := range ids {
		row, err := readDailyRefreshRow(ctx, tx, id, dailyCacheSelectSQL)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, false, err
		}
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

func publishDailyBatch(ctx context.Context, pool *db.Database, oldID int64, results []dailyPublication, box *securestore.Box) (bool, error) {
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
	// Stable row order across maintenance workers. The owner lock also
	// serializes every health write and ordinary daily publication.
	sort.Slice(results, func(i, j int) bool { return results[i].id < results[j].id })
	changed := false
	for i := range results {
		item := &results[i]
		if item.result.revision != revision || item.result.key.OldID != oldID {
			return false, nil
		}
		row, err := readDailyRefreshRow(ctx, tx, item.id, dailyCacheSelectSQL+" FOR UPDATE")
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return false, err
		}
		if row.key != item.result.key {
			return false, nil
		}
		if !row.dirty && row.previousRevision == revision {
			continue
		}
		if _, err = row.previous.OpenDailyResult(box, item.id, row.previousRevision); err != nil {
			return false, err
		}
		if err = writeDailyResult(ctx, tx, item.id, &item.result); err != nil {
			return false, err
		}
		changed = true
	}
	if !changed {
		return true, nil
	}
	return true, tx.Commit()
}
