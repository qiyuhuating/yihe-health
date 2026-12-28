package telemetryworkflow

import (
	"context"
	"database/sql"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
	"yihe-care/internal/db"

	"yihe-care/internal/db/dbtest"
	"yihe-care/internal/telemetryrepo"
)

func TestIdleWorkerPreservesDurableOrder(t *testing.T) {
	p := dbtest.MySQL(t)
	p.SetMaxOpenConns(1)
	p.SetMaxIdleConns(1)
	ctx := t.Context()
	now := time.Now().UTC()
	var processed []int64
	process := func(ctx context.Context, tx *sql.Tx, item telemetryrepo.DurableItem) error {
		processed = append(processed, item.ID)
		return telemetryrepo.MarkDurableDone(ctx, tx, item.ID, now)
	}
	check := func(idle bool, want int) {
		t.Helper()
		if got, err := drainReady(ctx, p, process, idle); err != nil || got != want {
			t.Fatalf("drainReady(idle=%v) = %d, %v; want %d", idle, got, err, want)
		}
	}
	check(false, 0)
	check(true, 0)
	for i, retry := range []time.Time{now.Add(time.Hour), now.Add(-time.Minute)} {
		if _, err := p.ExecContext(ctx, `INSERT INTO telemetry_inbox
 (device_id,elder_id,binding_epoch,request_id,payload,status,created_at,next_retry_at)
 VALUES(1,1,1,?,'fixture','pending',?,?)`, string(rune('a'+i)), now, retry); err != nil {
			t.Fatal(err)
		}
	}
	// A later ready row must not overtake an earlier retry.
	counter := func(name string) int64 {
		t.Helper()
		var key string
		var n int64
		if err := p.QueryRowContext(ctx, "SHOW SESSION STATUS LIKE ?", name).Scan(&key, &n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	begin, commit, rollback := counter("Com_begin"), counter("Com_commit"), counter("Com_rollback")
	for range 32 {
		check(true, 0)
	}
	if b, c, r := counter("Com_begin")-begin, counter("Com_commit")-commit, counter("Com_rollback")-rollback; b != 0 || c != 0 || r != 0 {
		t.Fatalf("blocked inbox issued transaction commands: begin=%d commit=%d rollback=%d", b, c, r)
	}
	t.Log("32 blocked inbox polls: zero BEGIN/COMMIT/ROLLBACK")
	// A cold worker still checks the locked queue, but performs no empty COMMIT.
	check(false, 0)
	if counter("Com_commit") != commit {
		t.Fatal("blocked cold drain committed without processing any item")
	}
	if len(processed) != 0 {
		t.Fatal("later row overtook the oldest pending row")
	}
	if _, err := p.ExecContext(ctx, "UPDATE telemetry_inbox SET next_retry_at=? WHERE request_id='a'", now.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	check(true, 2)
	if !slices.Equal(processed, []int64{1, 2}) {
		t.Fatalf("processed out of order: %v", processed)
	}
	check(true, 0)
	// Exercise the actual rollback script and forward migration against the
	// populated, fully migrated schema. Both preserve the durable rows.
	rollbackSQL, err := os.ReadFile("../../migrations/rollback/mysql_0052_telemetry_inbox_order.sql")
	if err != nil {
		t.Fatal(err)
	}
	for stmt := range strings.SplitSeq(string(rollbackSQL), ";") {
		if strings.TrimSpace(stmt) == "" {
			continue
		}
		if _, err := p.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	indexOrder := func(want string) {
		t.Helper()
		var got string
		err := p.QueryRowContext(ctx, `SELECT GROUP_CONCAT(COLUMN_NAME ORDER BY SEQ_IN_INDEX) FROM information_schema.STATISTICS
 WHERE TABLE_SCHEMA=DATABASE() AND TABLE_NAME='telemetry_inbox' AND INDEX_NAME='idx_telemetry_inbox_pending'`).Scan(&got)
		if err != nil || got != want {
			t.Fatalf("index order=%q want=%q err=%v", got, want, err)
		}
	}
	indexOrder("status,next_retry_at,id")
	if err := db.MigrateMySQL(ctx, p); err != nil {
		t.Fatal(err)
	}
	indexOrder("status,id,next_retry_at")
	var retained int
	if err := p.QueryRowContext(ctx, "SELECT COUNT(*) FROM telemetry_inbox WHERE status='done'").Scan(&retained); err != nil || retained != 2 {
		t.Fatalf("migration changed completed rows: %d %v", retained, err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := drainReady(cancelled, p, process, true); err == nil {
		t.Fatal("probe swallowed cancellation")
	}
}
