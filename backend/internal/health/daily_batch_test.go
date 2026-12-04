package health

import (
	"bytes"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	"yihe-care/internal/db"
	"yihe-care/internal/db/dbtest"
	"yihe-care/internal/securestore"
)

func dailyBatchFixture(t *testing.T) (*db.Database, *securestore.Box, []string, func(int64, float64)) {
	t.Helper()
	p := dbtest.Fixture(t)
	ctx := t.Context()
	box, err := securestore.New(base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{8}, 32)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = p.ExecContext(ctx, "INSERT INTO oldperson(old_id,name) VALUES(1,'batch owner'),(2,'other owner')"); err != nil {
		t.Fatal(err)
	}
	var ids []string
	var samples []Sample
	for day := range 4 {
		k := DailyKey{OldID: 1, Source: "watch", SourceDevice: "A", Metric: "heart_rate", Semantics: "instant", Day: fmt.Sprintf("2026-10-%02d", 22+day)}
		id := k.ID()
		ids = append(ids, id)
		if _, err = p.ExecContext(ctx, "INSERT INTO metric_daily(cache_key,old_id,source,source_device,metric,semantics,record_day,offset_minutes) VALUES(?,?,?,?,?,?,?,?)", id, k.OldID, k.Source, k.SourceDevice, k.Metric, k.Semantics, k.Day, k.OffsetMinutes); err != nil {
			t.Fatal(err)
		}
		for i := range 64 {
			at := time.Date(2026, 10, 22+day, 12, 0, i, 0, time.UTC)
			samples = append(samples, Sample{RecordID: fmt.Sprintf("sample-%d-%d", day, i), Source: k.Source, SourceDevice: k.SourceDevice, Metric: k.Metric, Semantics: k.Semantics, Unit: "count/min", Value: new(float64(72)), Start: at, End: at, Version: 1})
		}
	}
	save := func(samples []Sample) {
		t.Helper()
		b, err := PrepareBatch(samples)
		if err != nil {
			t.Fatal(err)
		}
		tx, err := p.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if _, _, err = b.SaveProtected(ctx, tx, Owner{OldID: 1}, box); err != nil {
			t.Fatal(err)
		}
		if err = tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < len(samples); i += 64 {
		save(samples[i : i+64])
	}
	correct := func(version int64, value float64) {
		sample := samples[0]
		sample.Version, sample.Value = version, new(value)
		save([]Sample{sample})
	}
	return p, box, ids, correct
}

func checkDailyBatch(t *testing.T, p *db.Database, box *securestore.Box, ids []string, firstMean float64) {
	t.Helper()
	ctx := t.Context()
	current, err := StatisticsRevision(ctx, p, 1)
	if err != nil {
		t.Fatal(err)
	}
	for i, id := range ids {
		var revision int64
		var dirty bool
		var stored ProjectionPayload
		if err = p.QueryRowContext(ctx, "SELECT computed_revision,dirty,result,result_cipher FROM metric_daily WHERE cache_key=?", id).Scan(&revision, &dirty, &stored.JSON, &stored.Cipher); err != nil {
			t.Fatal(err)
		}
		if dirty || revision != current || stored.Cipher == nil {
			t.Fatal("stale or unprotected result", id, revision, current, dirty)
		}
		raw, err := stored.OpenDailyResult(box, id, revision)
		if err != nil {
			t.Fatal(err)
		}
		var stats Statistics
		if err = json.Unmarshal(raw, &stats); err != nil {
			t.Fatal(err)
		}
		want := 72.0
		if i == 0 {
			want = firstMean
		}
		if stats.Count != 64 || stats.Mean == nil || *stats.Mean != want {
			t.Fatalf("%s stats=%+v mean=%v want=%v", id, stats, stats.Mean, want)
		}
	}
}
func TestDailyBatchPublicationAtomicAndStale(t *testing.T) {
	for _, set := range []bool{false, true} {
		name := "rows"
		if set {
			name = "set"
		}
		t.Run(name, func(t *testing.T) { testDailyBatchPublicationAtomicAndStale(t, set) })
	}
}
func testDailyBatchPublicationAtomicAndStale(t *testing.T, set bool) {
	p, box, ids, correct := dailyBatchFixture(t)
	ctx := t.Context()
	compute, publish := computeDailyBatch, publishDailyBatch
	if set {
		ctx = WithExperimentalDailySetSQL(ctx)
		compute, publish = computeDailySetBatch, publishDailySetBatch
	}
	results, fallback, err := compute(ctx, p, 1, ids, box)
	if err != nil || fallback || len(results) != 4 {
		t.Fatal(len(results), fallback, err)
	}
	correct(2, 136)
	if done, err := publish(ctx, p, 1, results, box); err != nil || done {
		t.Fatal("stale batch accepted", done, err)
	}
	dirtyCount := func() int {
		t.Helper()
		var count int
		if err := p.QueryRowContext(ctx, "SELECT COUNT(*) FROM metric_daily WHERE old_id=1 AND dirty=true").Scan(&count); err != nil {
			t.Fatal(err)
		}
		return count
	}
	if dirtyCount() != 4 {
		t.Fatal("stale batch lost dirty rows")
	}
	// Fail the final sorted publication, proving earlier writes roll back.
	sorted := append([]string(nil), ids...)
	slices.Sort(sorted)
	if _, err = p.ExecContext(ctx, "CREATE TRIGGER reject_daily_batch BEFORE UPDATE ON metric_daily FOR EACH ROW BEGIN IF OLD.cache_key='"+sorted[3]+"' THEN SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='reject final publication'; END IF; END"); err != nil {
		t.Fatal(err)
	}
	if err = RefreshDailyBatch(ctx, p, 1, ids, box); err == nil {
		t.Fatal("injected failure accepted")
	}
	if dirtyCount() != 4 {
		t.Fatal("partially published failed batch")
	}
	if _, err = p.ExecContext(ctx, "DROP TRIGGER reject_daily_batch"); err != nil {
		t.Fatal(err)
	}
	if err = RefreshDailyBatch(ctx, p, 1, ids, box); err != nil {
		t.Fatal(err)
	}
	checkDailyBatch(t, p, box, ids, 73)
	// Recompute after a correction, then prove a different publisher's clean
	// row is not overwritten by the original batch.
	correct(3, 72)
	if _, err = p.ExecContext(ctx, "UPDATE metric_daily SET dirty=true WHERE old_id=1"); err != nil {
		t.Fatal(err)
	}
	results, fallback, err = compute(ctx, p, 1, ids, box)
	if err != nil || fallback || len(results) != 4 {
		t.Fatal(len(results), fallback, err)
	}
	if err = RefreshDaily(ctx, p, ids[0], box); err != nil {
		t.Fatal(err)
	}
	var before, after string
	if err = p.QueryRowContext(ctx, "SELECT result_cipher FROM metric_daily WHERE cache_key=?", ids[0]).Scan(&before); err != nil {
		t.Fatal(err)
	}
	if done, err := publish(ctx, p, 1, results, box); err != nil || !done {
		t.Fatal(done, err)
	}
	if err = p.QueryRowContext(ctx, "SELECT result_cipher FROM metric_daily WHERE cache_key=?", ids[0]).Scan(&after); err != nil || before != after {
		t.Fatal("clean projection overwritten", err)
	}
	checkDailyBatch(t, p, box, ids, 72)
	if _, err = p.ExecContext(ctx, "UPDATE metric_daily SET dirty=true WHERE old_id=1"); err != nil {
		t.Fatal(err)
	}
	if _, err = p.ExecContext(ctx, "UPDATE health_sample SET payload_cipher='invalid' WHERE old_id=1 LIMIT 1"); err != nil {
		t.Fatal(err)
	}
	if err = RefreshDailyBatch(ctx, p, 1, ids, box); err == nil || dirtyCount() != 4 {
		t.Fatal("tampering not rejected", err)
	}
}

func dailyBatchBinlogPosition(t *testing.T, p *db.Database) (string, uint64) {
	t.Helper()
	var file, do, ignore, gtid string
	var pos uint64
	if err := p.QueryRowContext(t.Context(), "SHOW BINARY LOG STATUS").Scan(&file, &pos, &do, &ignore, &gtid); err != nil {
		t.Fatal(err)
	}
	return file, pos
}
func dailyBatchXids(t *testing.T, p *db.Database, file string, from, to uint64) int {
	t.Helper()
	rows, err := p.QueryContext(t.Context(), "SHOW BINLOG EVENTS IN ? FROM ?", file, from)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	last, count := from, 0
	for rows.Next() {
		var f, kind, info string
		var pos, server, end uint64
		if err = rows.Scan(&f, &pos, &kind, &server, &end, &info); err != nil {
			t.Fatal(err)
		}
		if end > to {
			break
		}
		if f != file || pos != last || end <= pos {
			t.Fatal("binlog discontinuity")
		}
		last = end
		if kind == "Xid" {
			count++
		}
	}
	if err = rows.Err(); err != nil || last != to {
		t.Fatal("incomplete binlog", err, last, to)
	}
	return count
}

func TestDailyBatchCommitAB(t *testing.T) {
	if os.Getenv("RUN_DAILY_BATCH_AB") != "1" {
		t.Skip("opt-in: isolated MySQL benchmark")
	}
	p, box, ids, _ := dailyBatchFixture(t)
	ctx := t.Context()
	var datadir string
	var redo, sync, order, compression int
	if err := p.QueryRowContext(ctx, "SELECT @@datadir,@@innodb_flush_log_at_trx_commit,@@sync_binlog,@@binlog_order_commits,@@binlog_transaction_compression").Scan(&datadir, &redo, &sync, &order, &compression); err != nil || datadir != os.Getenv("MIXED_STORAGE_ROOT")+"/data/" || redo != 1 || sync != 1 || order != 1 || compression != 0 {
		t.Fatal("requires isolated durable server", err)
	}
	const rounds = 24
	for _, arm := range []string{"A1", "B1", "B2", "A2"} {
		times := make([]float64, 0, rounds)
		xids := 0
		var written uint64
		for range rounds {
			if _, err := p.ExecContext(ctx, "UPDATE metric_daily SET dirty=true WHERE old_id=1"); err != nil {
				t.Fatal(err)
			}
			file, from := dailyBatchBinlogPosition(t, p)
			start := time.Now()
			if arm[0] == 'A' {
				for _, id := range ids {
					if err := RefreshDaily(ctx, p, id, box); err != nil {
						t.Fatal(err)
					}
				}
			} else {
				if err := RefreshDailyBatch(ctx, p, 1, ids, box); err != nil {
					t.Fatal(err)
				}
			}
			times = append(times, float64(time.Since(start))/float64(time.Millisecond))
			after, to := dailyBatchBinlogPosition(t, p)
			if file != after || to <= from {
				t.Fatal("invalid binlog interval")
			}
			count := dailyBatchXids(t, p, file, from, to)
			want := 1
			if arm[0] == 'A' {
				want = 4
			}
			if count != want {
				t.Fatal(arm, "expected Xids", want, "actual", count)
			}
			xids += count
			written += to - from
			checkDailyBatch(t, p, box, ids, 72)
		}
		slices.Sort(times)
		var total float64
		for _, v := range times {
			total += v
		}
		t.Logf("DAILY_BATCH arm=%s rounds=%d xids=%d bytes=%d mean_ms=%.6f p50_ms=%.6f p99_ms=%.6f", arm, rounds, xids, written, total/rounds, times[(rounds+1)/2-1], times[(99*rounds+99)/100-1])
		file, from := dailyBatchBinlogPosition(t, p)
		if err := RefreshDailyBatch(ctx, p, 1, ids, box); err != nil {
			t.Fatal(err)
		}
		after, to := dailyBatchBinlogPosition(t, p)
		if file != after || from != to {
			t.Fatal("clean batch wrote binlog")
		}
	}
}

// A mixed CASE update must retain SQL NULL versus JSON null and never
// convert a JSON document into a quoted JSON string.
func TestDailySetMixedPayloads(t *testing.T) {
	p, box, ids, _ := dailyBatchFixture(t)
	ctx := t.Context()
	results, fallback, err := computeDailySetBatch(ctx, p, 1, ids, box)
	if err != nil || fallback || len(results) != 4 {
		t.Fatal(len(results), fallback, err)
	}
	results[0].result.stored = ProjectionPayload{JSON: []byte(`{"count":7,"mean":71}`)}
	results[1].result.stored = ProjectionPayload{JSON: []byte("null")}
	results[1].result.message = "source conflict"
	results[2].result.stored = ProjectionPayload{}
	if done, err := publishDailySetBatch(ctx, p, 1, results, box); err != nil || !done {
		t.Fatal(done, err)
	}
	for i, r := range results {
		var stored ProjectionPayload
		var message string
		if err = p.QueryRowContext(ctx, "SELECT result,result_cipher,error_text FROM metric_daily WHERE cache_key=?", r.id).Scan(&stored.JSON, &stored.Cipher, &message); err != nil {
			t.Fatal(err)
		}
		if message != r.result.message {
			t.Fatal("error text changed", message)
		}
		if i == 3 {
			if stored.Cipher == nil || stored.JSON != nil || *stored.Cipher != *r.result.stored.Cipher {
				t.Fatal("protected result changed")
			}
		} else {
			if stored.Cipher != nil || (stored.JSON == nil) != (r.result.stored.JSON == nil) {
				t.Fatal("SQL NULL or cipher changed")
			}
			if i == 0 {
				var v Statistics
				if err = json.Unmarshal(stored.JSON, &v); err != nil || v.Count != 7 || v.Mean == nil || *v.Mean != 71 {
					t.Fatal("JSON object changed", string(stored.JSON), err)
				}
			}
			if i == 1 && string(stored.JSON) != "null" {
				t.Fatal("JSON null changed", string(stored.JSON))
			}
		}
	}
}
