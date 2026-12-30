package handlers

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"yihe-care/internal/db"
	"yihe-care/internal/db/dbtest"
)

// Hold the device and command primary record locks used by ACK, then wait
// for maintenance to block. ACK must still be able to update its command
// and commit. Either transaction being selected as a deadlock victim is a bug.
func TestCommandMaintenanceDeviceLockOrder(t *testing.T) {
	pool := dbtest.Fixture(t)
	seedDevice(t, pool)
	h := testHandler(t, pool)
	now := time.Now().UTC()
	mustExec(t, pool, seedMaintenanceSQL, 1, 1, "lock-order", "location", "sent", 1, "token", now.Add(-time.Hour), now.Add(time.Hour))
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	tx, err := pool.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var id int64
	if err = tx.QueryRowContext(ctx, "SELECT device_id FROM device WHERE device_id=1 FOR UPDATE").Scan(&id); err != nil {
		t.Fatal(err)
	}
	var commandID int64
	var status string
	if err = tx.QueryRowContext(ctx, "SELECT id,status FROM device_command WHERE device_id=1 AND request_key='lock-order'").Scan(&commandID, &status); err != nil {
		t.Fatal(err)
	}
	if err = tx.QueryRowContext(ctx, "SELECT status FROM device_command WHERE id=? FOR UPDATE", commandID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- h.CapabilityTick(ctx) }()
	waitCommandMaintenanceLock(t, ctx, pool, done)
	if status != "sent" {
		t.Fatalf("maintenance crossed the device lock: %s", status)
	}
	if _, err = tx.ExecContext(ctx, "UPDATE device_command SET status='acked',acked_at=CURRENT_TIMESTAMP(6) WHERE id=?", commandID); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	select {
	case err = <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	var token string
	if err = pool.QueryRowContext(ctx, "SELECT status,delivery_token FROM device_command WHERE request_key='lock-order'").Scan(&status, &token); err != nil || status != "acked" || token != "token" {
		t.Fatalf("ACK was not preserved: %s %s %v", status, token, err)
	}
}

// More than one parameter batch must still be one atomic transaction. The
// last device has no device row; orphan cancellation must not be lost.
func TestCommandMaintenanceBatchAtomicity(t *testing.T) {
	pool := dbtest.Fixture(t)
	seedDevice(t, pool)
	h := testHandler(t, pool)
	ctx := t.Context()
	now := time.Now().UTC()
	tx, err := pool.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	const total = 257
	for id := 1; id <= total; id++ {
		// A mixture of existing and missing device IDs is intentional.
		if id > 1 && id < total {
			if _, err = tx.ExecContext(ctx, "INSERT INTO device(device_id,device_no,secret,old_id) VALUES(?,CONCAT('LOCK-',?), 'test',1)", id, id); err != nil {
				t.Fatal(err)
			}
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO device_command
            (device_id,old_id,epoch,request_key,action,ttl_seconds,wire_type,channel,wire_action,status,attempts,max_attempts,delivery_token,retry_at,expires_at,created_by)
            VALUES (?,1,1,'batch','location',300,'K1','gprs','get_locationdata','sent',1,3,'token',?,?,1)`, id, now.Add(-time.Hour), now.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	mustExec(t, pool, `CREATE TRIGGER reject_last_maintenance BEFORE UPDATE ON device_command
        FOR EACH ROW BEGIN
        IF OLD.device_id=257 THEN SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='last batch blocked'; END IF;
        END`)
	if err = h.CapabilityTick(ctx); err == nil {
		t.Fatal("expected last batch failure")
	}
	var count int
	if err = pool.QueryRowContext(ctx, "SELECT count(*) FROM device_command WHERE status='sent' AND delivery_token='token'").Scan(&count); err != nil || count != total {
		t.Fatalf("earlier batch partially committed: %d %v", count, err)
	}
	mustExec(t, pool, "DROP TRIGGER reject_last_maintenance")
	if err = h.CapabilityTick(ctx); err != nil {
		t.Fatal(err)
	}
	if err = pool.QueryRowContext(ctx, "SELECT count(*) FROM device_command WHERE (device_id<257 AND status='pending' AND delivery_token IS NULL) OR (device_id=257 AND status='cancelled' AND delivery_token='token')").Scan(&count); err != nil || count != total {
		t.Fatalf("incorrect transition across batches: %d %v", count, err)
	}
}

// Unrelated active devices (including their command primary records) must
// not be locked by a maintenance scan. SOS and delivery use those same rows.
func TestCommandMaintenanceUnrelatedDevice(t *testing.T) {
	pool := dbtest.Fixture(t)
	seedDevice(t, pool)
	h := testHandler(t, pool)
	mustExec(t, pool, "INSERT INTO device(device_id,device_no,secret,old_id) VALUES(2,'WATCH002','test',1)")
	now := time.Now().UTC()
	mustExec(t, pool, seedMaintenanceSQL, 1, 1, "due", "location", "sent", 1, "token", now.Add(-time.Hour), now.Add(time.Hour))
	// seedMaintenanceSQL fixes device_id=1, so move the second row to
	// device 2 before it is exposed to the concurrent transactions.
	mustExec(t, pool, seedMaintenanceSQL, 1, 1, "future", "location", "sent", 1, "live", now.Add(time.Hour), now.Add(time.Hour))
	mustExec(t, pool, "UPDATE device_command SET device_id=2 WHERE request_key='future'")
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	tx, err := pool.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var id int64
	if err = tx.QueryRowContext(ctx, "SELECT device_id FROM device WHERE device_id=2 FOR UPDATE").Scan(&id); err != nil {
		t.Fatal(err)
	}
	if err = tx.QueryRowContext(ctx, "SELECT id FROM device_command WHERE device_id=2").Scan(&id); err != nil {
		t.Fatal(err)
	}
	if err = tx.QueryRowContext(ctx, "SELECT id FROM device_command WHERE id=? FOR UPDATE", id).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if err = h.CapabilityTick(ctx); err != nil {
		t.Fatal("maintenance waited on unrelated device", err)
	}
	var state string
	if err = pool.QueryRowContext(ctx, "SELECT status FROM device_command WHERE request_key='due'").Scan(&state); err != nil || state != "pending" {
		t.Fatal(state, err)
	}
	if err = tx.QueryRowContext(ctx, "SELECT status FROM device_command WHERE id=?", id).Scan(&state); err != nil || state != "sent" {
		t.Fatal(state, err)
	}
}

func waitCommandMaintenanceLock(t *testing.T, ctx context.Context, pool *db.Database, done <-chan error) {
	t.Helper()
	var err error
	const waitSQL = `SELECT count(*) FROM performance_schema.data_lock_waits w
        JOIN performance_schema.data_locks l ON l.ENGINE_LOCK_ID=w.REQUESTING_ENGINE_LOCK_ID AND l.ENGINE=w.ENGINE
        WHERE l.OBJECT_SCHEMA=DATABASE() AND l.OBJECT_NAME IN ('device','device_command')`
	for {
		var waits int
		if err = pool.QueryRowContext(ctx, waitSQL).Scan(&waits); err != nil {
			t.Fatal(err)
		}
		if waits > 0 {
			break
		}
		select {
		case err = <-done:
			t.Fatalf("maintenance did not wait for ACK: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(5 * time.Millisecond):
		}
	}
}

// The selection read can precede a rebind. The final locked recheck must use
// the new epoch rather than the consistent-read snapshot used for candidates.
func TestCommandMaintenanceRebindWhileWaiting(t *testing.T) {
	pool := dbtest.Fixture(t)
	seedDevice(t, pool)
	mustExec(t, pool, "INSERT INTO oldperson(old_id,name) VALUES(2,'new owner')")
	h := testHandler(t, pool)
	now := time.Now().UTC()
	mustExec(t, pool, seedMaintenanceSQL, 1, 1, "rebind", "location", "sent", 1, "token", now.Add(-time.Hour), now.Add(time.Hour))
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	tx, err := pool.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var id int64
	if err = tx.QueryRowContext(ctx, "SELECT device_id FROM device WHERE device_id=1 FOR UPDATE").Scan(&id); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- h.CapabilityTick(ctx) }()
	waitCommandMaintenanceLock(t, ctx, pool, done)
	if _, err = tx.ExecContext(ctx, "UPDATE device SET old_id=2 WHERE device_id=1"); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	select {
	case err = <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	var epoch, owner int64
	if err = pool.QueryRowContext(ctx, "SELECT health_epoch,old_id FROM device WHERE device_id=1").Scan(&epoch, &owner); err != nil || epoch != 2 || owner != 2 {
		t.Fatalf("rebind did not change the database epoch: %d %d %v", epoch, owner, err)
	}
	var status, token string
	if err = pool.QueryRowContext(ctx, "SELECT status,delivery_token FROM device_command WHERE request_key='rebind'").Scan(&status, &token); err != nil || status != "cancelled" || token != "token" {
		t.Fatalf("stale binding used by maintenance: %s %s %v", status, token, err)
	}
}
