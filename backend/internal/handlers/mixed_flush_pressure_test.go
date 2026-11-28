package handlers

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"
)

// An isolated causal challenge, not a recommended production setting.
// Keep commit durability and IO capacity unchanged; vary only the dirty
// page threshold after draining the same initial dirty-page backlog.
func prepareMixedFlushPressure(t *testing.T, db *sql.DB) {
	t.Helper()
	arm := os.Getenv("MIXED_FLUSH_PRESSURE")
	if arm == "" {
		return
	}
	if arm != "drain" && (os.Getenv("MIXED_PS_FILE_MODE") != "1" || os.Getenv("MIXED_PS_FILE_TRACE") == "") {
		t.Fatal("flush challenge requires exclusive native file tracing")
	}
	var threshold float64
	switch arm {
	case "drain":
		// Restore original thresholds before the measured load.
	case "baseline":
		threshold = 90
	case "eager":
		threshold = 1
	default:
		t.Fatal("MIXED_FLUSH_PRESSURE must be drain, baseline or eager")
	}
	ctx := t.Context()
	var oldMax, oldLow float64
	if err := db.QueryRowContext(ctx, "SELECT @@GLOBAL.innodb_max_dirty_pages_pct,@@GLOBAL.innodb_max_dirty_pages_pct_lwm").Scan(&oldMax, &oldLow); err != nil {
		t.Fatal(err)
	}
	set := func(ctx context.Context, max, low float64) error {
		if _, err := db.ExecContext(ctx, "SET GLOBAL innodb_max_dirty_pages_pct_lwm=0"); err != nil {
			return err
		}
		if _, err := db.ExecContext(ctx, "SET GLOBAL innodb_max_dirty_pages_pct=?", max); err != nil {
			return err
		}
		_, err := db.ExecContext(ctx, "SET GLOBAL innodb_max_dirty_pages_pct_lwm=?", low)
		return err
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := set(ctx, oldMax, oldLow); err != nil {
			t.Error(err)
		}
	})
	if err := set(ctx, 0, 0); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(20 * time.Second)
	var key string
	var dirty uint64
	for {
		if err := db.QueryRowContext(ctx, "SHOW GLOBAL STATUS LIKE 'Innodb_buffer_pool_pages_dirty'").Scan(&key, &dirty); err != nil {
			t.Fatal(err)
		}
		if dirty <= 64 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("initial dirty-page backlog did not drain: %d", dirty)
		}
		time.Sleep(100 * time.Millisecond)
	}
	lowTarget := 0.0
	if arm == "drain" {
		threshold, lowTarget = oldMax, oldLow
	}
	if err := set(ctx, threshold, lowTarget); err != nil {
		t.Fatal(err)
	}
	var actual, low float64
	var redo, binlog uint64
	if err := db.QueryRowContext(ctx, "SELECT @@GLOBAL.innodb_max_dirty_pages_pct,@@GLOBAL.innodb_max_dirty_pages_pct_lwm,@@GLOBAL.innodb_flush_log_at_trx_commit,@@GLOBAL.sync_binlog").Scan(&actual, &low, &redo, &binlog); err != nil {
		t.Fatal(err)
	}
	if actual != threshold || low != lowTarget || redo != 1 || binlog != 1 {
		t.Fatalf("unexpected flush configuration: threshold=%v lwm=%v redo=%d binlog=%d", actual, low, redo, binlog)
	}
	t.Logf("MIXED_FLUSH_PRESSURE arm=%s initial_dirty_pages=%d threshold=%g lwm=%g redo=%d binlog=%d", arm, dirty, actual, low, redo, binlog)
}
