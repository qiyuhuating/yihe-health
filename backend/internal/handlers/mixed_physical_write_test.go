package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Isolate write accounting from the arrival latency window. A clean initial
// and final buffer pool includes deferred flush work without imposing eager
// flushing during traffic. Only use this on an exclusive disposable instance.
func mixedPhysicalDrain(t *testing.T, db *sql.DB, phase string) {
	t.Helper()
	ctx := t.Context()
	var max, low float64
	var redo, binlog uint64
	if err := db.QueryRowContext(ctx, "SELECT @@GLOBAL.innodb_max_dirty_pages_pct,@@GLOBAL.innodb_max_dirty_pages_pct_lwm,@@GLOBAL.innodb_flush_log_at_trx_commit,@@GLOBAL.sync_binlog").Scan(&max, &low, &redo, &binlog); err != nil {
		t.Fatal(err)
	}
	if redo != 1 || binlog != 1 {
		t.Fatal("durability gate")
	}
	set := func(ctx context.Context, q string, args ...any) error {
		_, err := db.ExecContext(ctx, q, args...)
		return err
	}
	restore := func() {
		c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := set(c, "SET GLOBAL innodb_max_dirty_pages_pct=?", max); err != nil {
			t.Error(err)
		}
		if err := set(c, "SET GLOBAL innodb_max_dirty_pages_pct_lwm=?", low); err != nil {
			t.Error(err)
		}
	}
	defer restore()
	if err := set(ctx, "SET GLOBAL innodb_max_dirty_pages_pct_lwm=0"); err != nil {
		t.Fatal(err)
	}
	if err := set(ctx, "SET GLOBAL innodb_max_dirty_pages_pct=0"); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	before := mixedPhysicalGauges(t, db)
	var cleanSince time.Time
	for {
		g := mixedPhysicalGauges(t, db)
		if g["Innodb_buffer_pool_pages_dirty"] == 0 && g["Innodb_data_pending_writes"] == 0 && g["Innodb_data_pending_fsyncs"] == 0 {
			if cleanSince.IsZero() {
				cleanSince = time.Now()
			} else if time.Since(cleanSince) >= 200*time.Millisecond {
				break
			}
		} else {
			cleanSince = time.Time{}
		}
		if time.Since(start) > 30*time.Second {
			t.Fatalf("dirty-page drain timed out: %v", g)
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Logf("MIXED_PHYSICAL_DRAIN phase=%s initial_dirty=%d final_dirty=0 duration_ms=%.3f", phase, before["Innodb_buffer_pool_pages_dirty"], float64(time.Since(start))/float64(time.Millisecond))
}

func mixedPhysicalGauges(t *testing.T, db *sql.DB) map[string]uint64 {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), `SHOW GLOBAL STATUS WHERE Variable_name IN ('Innodb_buffer_pool_pages_dirty','Innodb_buffer_pool_pages_flushed','Innodb_dblwr_pages_written','Innodb_dblwr_writes','Innodb_data_pending_writes','Innodb_data_pending_fsyncs','Innodb_lsn_current','Innodb_lsn_last_checkpoint')`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]uint64{}
	for rows.Next() {
		var k string
		var v uint64
		if err := rows.Scan(&k, &v); err != nil {
			t.Fatal(err)
		}
		out[k] = v
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"Innodb_buffer_pool_pages_dirty", "Innodb_buffer_pool_pages_flushed", "Innodb_dblwr_pages_written", "Innodb_dblwr_writes", "Innodb_data_pending_writes", "Innodb_data_pending_fsyncs"} {
		if _, ok := out[k]; !ok {
			t.Fatalf("missing counter %s", k)
		}
	}
	return out
}

// Attribute file writes to the fixture tablespace, not to a logical SQL row.
// File-instance counters can include repeated flushes and extent allocation.
func mixedTableFileBytes(t *testing.T, db *sql.DB) map[string]uint64 {
	t.Helper()
	var schema string
	if err := db.QueryRowContext(t.Context(), "SELECT DATABASE()").Scan(&schema); err != nil {
		t.Fatal(err)
	}
	rows, err := db.QueryContext(t.Context(), "SELECT FILE_NAME,SUM_NUMBER_OF_BYTES_WRITE FROM performance_schema.file_summary_by_instance WHERE EVENT_NAME='wait/io/file/innodb/innodb_data_file'")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]uint64{}
	for rows.Next() {
		var file string
		var n uint64
		if err := rows.Scan(&file, &n); err != nil {
			t.Fatal(err)
		}
		if filepath.Base(filepath.Dir(file)) == schema && strings.HasSuffix(file, ".ibd") {
			out[filepath.Base(file)] += n
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}
func mixedFileDelta(before, after map[string]uint64) map[string]uint64 {
	out := map[string]uint64{}
	for k, n := range after {
		if n >= before[k] && n > before[k] {
			out[k] = n - before[k]
		}
	}
	return out
}

func logMixedPhysicalWrite(t *testing.T, db *sql.DB, before, traffic mixedDBSnapshot, initial, end, initialFiles, endFiles map[string]uint64) {
	t.Helper()
	mixedPhysicalDrain(t, db, "after_traffic")
	final := readMixedDBSnapshot(t, db)
	drained := mixedPhysicalGauges(t, db)
	finalFiles := mixedTableFileBytes(t, db)
	v := map[string]any{"initial": initial, "traffic_end": end, "drained": drained, "traffic": traffic.delta(before), "deferred": final.delta(traffic), "complete": final.delta(before), "table_traffic": mixedFileDelta(initialFiles, endFiles), "table_deferred": mixedFileDelta(endFiles, finalFiles), "table_complete": mixedFileDelta(initialFiles, finalFiles)}
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("MIXED_PHYSICAL_WRITE %s", raw)
}

func mixedPhysicalEnabled(t *testing.T, fixed bool) bool {
	t.Helper()
	enabled := os.Getenv("MIXED_PHYSICAL_WRITE") == "1"
	if enabled && (!fixed || os.Getenv("MIXED_FLUSH_PRESSURE") != "" || os.Getenv("MIXED_PS_FILE_TRACE") != "") {
		t.Fatal("physical accounting requires exclusive fixed-arrival fixture, no concurrent tracing/pressure experiment")
	}
	return enabled
}
