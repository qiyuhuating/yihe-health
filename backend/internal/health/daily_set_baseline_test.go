package health

import (
	"os"
	"slices"
	"testing"
	"time"

	"yihe-care/internal/observability"
)

func TestDailySetAB(t *testing.T) {
	if os.Getenv("RUN_DAILY_SET_AB") != "1" {
		t.Skip("opt-in: isolated MySQL benchmark")
	}
	p, box, ids, _ := dailyBatchFixture(t)
	p.SetMaxOpenConns(1)
	p.SetMaxIdleConns(1)
	ctx := t.Context()
	var datadir string
	var redo, sync, order, compression int
	if err := p.QueryRowContext(ctx, "SELECT @@datadir,@@innodb_flush_log_at_trx_commit,@@sync_binlog,@@binlog_order_commits,@@binlog_transaction_compression").Scan(&datadir, &redo, &sync, &order, &compression); err != nil || datadir != os.Getenv("MIXED_STORAGE_ROOT")+"/data/" || redo != 1 || sync != 1 || order != 1 || compression != 0 {
		t.Fatal("requires isolated durable server", err)
	}
	counters := func() (int64, int64) {
		var name string
		var selects, updates int64
		if err := p.QueryRowContext(ctx, "SHOW SESSION STATUS LIKE 'Com_select'").Scan(&name, &selects); err != nil {
			t.Fatal(err)
		}
		if err := p.QueryRowContext(ctx, "SHOW SESSION STATUS LIKE 'Com_update'").Scan(&name, &updates); err != nil {
			t.Fatal(err)
		}
		return selects, updates
	}
	const rounds = 48
	for _, arm := range []string{"A1", "B1", "B2", "A2"} {
		var times, holds []float64
		var selects, updates int64
		var written uint64
		for range rounds {
			if _, err := p.ExecContext(ctx, "UPDATE metric_daily SET dirty=true WHERE old_id=1"); err != nil {
				t.Fatal(err)
			}
			file, from := dailyBatchBinlogPosition(t, p)
			a, b := counters()
			traceCtx := observability.WithTransactionTrace(ctx, func(stage string, d time.Duration) {
				if stage == "daily_owner_hold" {
					holds = append(holds, float64(d)/float64(time.Millisecond))
				}
			})
			start := time.Now()
			compute, publish := computeDailySetBatch, publishDailySetBatch
			if arm[0] == 'A' {
				compute, publish = computeDailyBatch, publishDailyBatch
			}
			results, fallback, err := compute(traceCtx, p, 1, ids, box)
			if err != nil || fallback || len(results) != 4 {
				t.Fatal(len(results), fallback, err)
			}
			if done, err := publish(traceCtx, p, 1, results, box); err != nil || !done {
				t.Fatal(done, err)
			}
			times = append(times, float64(time.Since(start))/float64(time.Millisecond))
			c, d := counters()
			selects += c - a
			updates += d - b
			after, to := dailyBatchBinlogPosition(t, p)
			if after != file || to <= from || dailyBatchXids(t, p, file, from, to) != 1 {
				t.Fatal("bad binlog boundary")
			}
			written += to - from
			checkDailyBatch(t, p, box, ids, 72)
		}
		if len(holds) != rounds {
			t.Fatal("missing lock timing")
		}
		wantSelect, wantUpdate := int64(8), int64(1)
		if arm[0] == 'A' {
			wantSelect, wantUpdate = 14, 4
		}
		if selects != wantSelect*rounds || updates != wantUpdate*rounds {
			t.Fatal(arm, "unexpected statement counts", selects, updates)
		}
		stats := func(v []float64) (float64, float64, float64) {
			slices.Sort(v)
			var sum float64
			for _, n := range v {
				sum += n
			}
			return sum / float64(len(v)), v[(len(v)+1)/2-1], v[(99*len(v)+99)/100-1]
		}
		mean, p50, p99 := stats(times)
		hm, h50, h99 := stats(holds)
		t.Logf("DAILY_SET arm=%s rounds=%d selects=%d updates=%d xids=%d bytes=%d mean_ms=%.6f p50_ms=%.6f p99_ms=%.6f hold_mean_ms=%.6f hold_p50_ms=%.6f hold_p99_ms=%.6f", arm, rounds, selects, updates, rounds, written, mean, p50, p99, hm, h50, h99)
	}
}
