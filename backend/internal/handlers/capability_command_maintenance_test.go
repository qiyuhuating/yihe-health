package handlers

import (
	"context"
	"database/sql"
	"net/http"
	"os"
	"sort"
	"testing"
	"time"
	"yihe-care/internal/db/dbtest"
)

// Test the original predicates against the single-statement implementation.
// Invalid binding takes precedence over both retry and timeout. Terminal
// states and tokens must not change; retry alone clears the token.
func TestCommandMaintenanceAtomicTransitions(t *testing.T) {
	pool := dbtest.Fixture(t)
	seedDevice(t, pool)
	h := testHandler(t, pool)
	seedMaintenanceRows(t, h)
	// A failure in the retry branch must roll back cancellation and expiry
	// in the same statement as well.
	mustExec(t, pool, `CREATE TRIGGER reject_maintenance_retry BEFORE UPDATE ON device_command
 FOR EACH ROW BEGIN
 IF OLD.request_key='retry' THEN SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='retry blocked'; END IF;
 END`)
	if err := h.CapabilityTick(t.Context()); err == nil {
		t.Fatal("expected atomic maintenance failure")
	}
	for _, r := range maintenanceRows {
		var state string
		var token sql.NullString
		if err := pool.QueryRowContext(t.Context(), "SELECT status,delivery_token FROM device_command WHERE request_key=?", r.key).Scan(&state, &token); err != nil || state != r.state || token.String != r.token || token.Valid != (r.token != "") {
			t.Fatalf("failed maintenance partially committed %s: %s %v %v", r.key, state, token, err)
		}
	}
	mustExec(t, pool, "DROP TRIGGER reject_maintenance_retry")
	if err := h.CapabilityTick(t.Context()); err != nil {
		t.Fatal(err)
	}
	checkMaintenanceRows(t, h)
	if err := h.CapabilityTick(t.Context()); err != nil {
		t.Fatal(err)
	}
	checkMaintenanceRows(t, h)

	// A simultaneous device ACK and retry may win in either order; neither
	// may overwrite the other's terminal state or retain a stale token.
	mustExec(t, pool, "UPDATE device_command SET status='sent',delivery_token='retry-token' WHERE request_key='retry'")
	var id int64
	if err := pool.QueryRowContext(t.Context(), "SELECT id FROM device_command WHERE request_key='retry'").Scan(&id); err != nil {
		t.Fatal(err)
	}
	ack := commandCredentials()
	ack["commandId"], ack["deliveryToken"], ack["result"] = id, "retry-token", "executed"
	start := make(chan struct{})
	maintenanceDone := make(chan error, 1)
	ackDone := make(chan int, 1)
	go func() { <-start; maintenanceDone <- h.CapabilityTick(t.Context()) }()
	go func() { <-start; ackDone <- callAPI(h.commandAck, ack).Code }()
	close(start)
	if err := <-maintenanceDone; err != nil {
		t.Fatal(err)
	}
	code := <-ackDone
	var state string
	var token sql.NullString
	if err := pool.QueryRowContext(t.Context(), "SELECT status,delivery_token FROM device_command WHERE id=?", id).Scan(&state, &token); err != nil {
		t.Fatal(err)
	}
	switch code {
	case http.StatusOK:
		if state != "acked" || !token.Valid || token.String != "retry-token" {
			t.Fatal("ack overwritten", state, token)
		}
	case http.StatusConflict:
		if state != "pending" || token.Valid {
			t.Fatal("retry lost token fencing", state, token)
		}
	default:
		t.Fatal("unexpected concurrent ack response", code)
	}
}

const seedMaintenanceSQL = `INSERT INTO device_command
 (device_id,old_id,epoch,request_key,action,ttl_seconds,wire_type,channel,wire_action,status,attempts,max_attempts,delivery_token,retry_at,expires_at,created_by)
 VALUES (1,?,?,?,?,300,'K1','gprs','get_locationdata',?,?,3,?,?,?,1)`

type maintenanceFixture struct {
	key, state    string
	epoch         int
	attempts      int
	retry, expiry time.Duration
	token, want   string
	clear         bool
}

var maintenanceRows = []maintenanceFixture{
	{"cancel-expired", "sent", 2, 3, -time.Hour, -time.Hour, "cancel-token", "cancelled", false},
	{"cancel-retry", "sent", 2, 1, -time.Hour, time.Hour, "cancel-retry-token", "cancelled", false},
	{"expired", "pending", 1, 0, time.Hour, -time.Hour, "", "timeout", false},
	{"attempts", "sent", 1, 3, -time.Hour, time.Hour, "attempt-token", "timeout", false},
	{"retry", "sent", 1, 1, -time.Hour, time.Hour, "retry-token", "pending", true},
	{"not-due", "sent", 1, 1, time.Hour, time.Hour, "live-token", "sent", false},
	{"pending", "pending", 1, 0, -time.Hour, time.Hour, "", "pending", false},
	{"terminal", "acked", 2, 3, -time.Hour, -time.Hour, "ack-token", "acked", false},
}

func seedMaintenanceRows(t *testing.T, h *Handler) {
	t.Helper()
	now := time.Now().UTC()
	for _, r := range maintenanceRows {
		var token any
		if r.token != "" {
			token = r.token
		}
		mustExec(t, h.DB, seedMaintenanceSQL, 1, r.epoch, r.key, "location", r.state, r.attempts, token, now.Add(r.retry), now.Add(r.expiry))
	}
}
func checkMaintenanceRows(t *testing.T, h *Handler) {
	t.Helper()
	for _, r := range maintenanceRows {
		var state string
		var token sql.NullString
		var attempts int
		if err := h.DB.QueryRowContext(t.Context(), "SELECT status,delivery_token,attempts FROM device_command WHERE request_key=?", r.key).Scan(&state, &token, &attempts); err != nil {
			t.Fatal(err)
		}
		want := r.token
		if r.clear {
			want = ""
		}
		if state != r.want || token.Valid != (want != "") || token.String != want || attempts != r.attempts {
			t.Fatalf("%s state=%s token=%v attempts=%d", r.key, state, token, attempts)
		}
	}
}

func legacyMaintainCommands(ctx context.Context, h *Handler) error {
	for _, q := range []string{
		"UPDATE device_command SET status='cancelled' WHERE status IN ('pending','sent') AND NOT " + commandBindingValid,
		"UPDATE device_command SET status='timeout' WHERE status IN ('pending','sent') AND " + commandExpired,
		"UPDATE device_command SET status='pending',delivery_token=NULL WHERE " + commandRetryDue,
	} {
		if _, err := h.DB.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	return nil
}

func TestCommandMaintenanceCommitAB(t *testing.T) {
	if os.Getenv("RUN_COMMAND_MAINTENANCE_AB") != "1" {
		t.Skip("opt-in: isolated MySQL A/B")
	}
	pool := dbtest.Fixture(t)
	var datadir string
	var flush, sync, order, compression int
	if err := pool.QueryRowContext(t.Context(), "SELECT @@datadir,@@innodb_flush_log_at_trx_commit,@@sync_binlog,@@binlog_order_commits,@@binlog_transaction_compression").Scan(&datadir, &flush, &sync, &order, &compression); err != nil || datadir != os.Getenv("MIXED_STORAGE_ROOT")+"/data/" || flush != 1 || sync != 1 || order != 1 || compression != 0 {
		t.Fatal("requires isolated fully durable server", err)
	}
	seedDevice(t, pool)
	h := testHandler(t, pool)
	seedMaintenanceRows(t, h)
	reset := func() {
		for _, r := range maintenanceRows {
			var token any
			if r.token != "" {
				token = r.token
			}
			mustExec(t, pool, "UPDATE device_command SET status=?,delivery_token=? WHERE request_key=?", r.state, token, r.key)
		}
	}
	// Per-cycle binlog boundaries exclude fixture resets. Only the maintenance
	// statement(s) are timed; SHOW BINLOG EVENTS is outside the timed interval.
	position := func() (string, uint64) {
		var file, doDB, ignoreDB, gtid string
		var pos uint64
		if err := pool.QueryRowContext(t.Context(), "SHOW BINARY LOG STATUS").Scan(&file, &pos, &doDB, &ignoreDB, &gtid); err != nil {
			t.Fatal(err)
		}
		return file, pos
	}
	const rounds = 24
	for _, arm := range []string{"A1", "B1", "B2", "A2"} {
		legacy := arm[0] == 'A'
		var times []float64
		xids, bytes := 0, uint64(0)
		for range rounds {
			reset()
			file, before := position()
			started := time.Now()
			var err error
			if legacy {
				err = legacyMaintainCommands(t.Context(), h)
			} else {
				err = h.maintainDeviceCommands(t.Context())
			}
			times = append(times, float64(time.Since(started))/float64(time.Millisecond))
			if err != nil {
				t.Fatal(err)
			}
			afterFile, after := position()
			if afterFile != file || after <= before {
				t.Fatal("invalid binlog interval")
			}
			rows, err := pool.QueryContext(t.Context(), "SHOW BINLOG EVENTS IN ? FROM ?", file, before)
			if err != nil {
				t.Fatal(err)
			}
			count := 0
			last := before
			for rows.Next() {
				var eventFile, kind, info string
				var pos, server, end uint64
				if err = rows.Scan(&eventFile, &pos, &kind, &server, &end, &info); err != nil {
					rows.Close()
					t.Fatal(err)
				}
				if end > after {
					break
				}
				if eventFile != file || pos != last || end <= pos {
					rows.Close()
					t.Fatal("binlog gap")
				}
				last = end
				if kind == "Xid" {
					count++
				}
			}
			if err = rows.Err(); err != nil {
				rows.Close()
				t.Fatal(err)
			}
			rows.Close()
			want := 1
			if legacy {
				want = 3
			}
			if last != after || count != want {
				t.Fatalf("%s expected %d committed Xids, got %d", arm, want, count)
			}
			xids += count
			bytes += after - before
			checkMaintenanceRows(t, h)
		}
		sort.Float64s(times)
		var total float64
		for _, v := range times {
			total += v
		}
		t.Logf("COMMAND_MAINTENANCE arm=%s rounds=%d xids=%d bytes=%d mean_ms=%.6f p50_ms=%.6f p99_ms=%.6f", arm, rounds, xids, bytes, total/rounds, times[(rounds+1)/2-1], times[(99*rounds+99)/100-1])
		// Ensure an unchanged second cycle does not write any new transaction.
		file, before := position()
		if err := h.maintainDeviceCommands(t.Context()); err != nil {
			t.Fatal(err)
		}
		afterFile, after := position()
		if file != afterFile || before != after {
			t.Fatalf("idle cycle wrote binlog %d bytes", after-before)
		}
	}
}
