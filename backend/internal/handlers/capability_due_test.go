package handlers

import (
	"testing"
	"time"
	"yihe-care/internal/db/dbtest"
)

// Keep the same connection for session counters. A live command with a
// valid binding and future deadline must not enter the UPDATE path.
func TestCapabilitySkipsNotDueCommands(t *testing.T) {
	p := dbtest.Fixture(t)
	seedDevice(t, p)
	h := testHandler(t, p)
	p.SetMaxOpenConns(1)
	p.SetMaxIdleConns(1)
	now := time.Now().UTC()
	for _, r := range maintenanceRows {
		if r.key != "pending" && r.key != "not-due" {
			continue
		}
		var token any
		if r.token != "" {
			token = r.token
		}
		mustExec(t, p, seedMaintenanceSQL, 1, r.epoch, r.key, "location", r.state, r.attempts, token, now.Add(time.Hour), now.Add(time.Hour))
	}
	counter := func(key string) int64 {
		t.Helper()
		var name string
		var n int64
		if err := p.QueryRowContext(t.Context(), "SHOW SESSION STATUS LIKE ?", key).Scan(&name, &n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := counter("Com_update")
	selectsBefore := counter("Com_select")
	for range 32 {
		if err := h.CapabilityTick(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	delta := counter("Com_update") - before
	selects := counter("Com_select") - selectsBefore
	if selects != 32 {
		t.Fatalf("not-due commands and clean daily projections: %d SELECT statements, want 32", selects)
	}
	t.Logf("not-due commands: 32 ticks, %d UPDATE and %d SELECT statements", delta, selects)
	if delta != 0 {
		t.Fatalf("non-due commands entered UPDATE path %d times", delta)
	}
	// Due-time and binding changes must still be detected on the next tick.
	mustExec(t, p, "UPDATE device_command SET expires_at=? WHERE request_key='pending'", now.Add(-time.Minute))
	mustExec(t, p, "UPDATE device_command SET retry_at=? WHERE request_key='not-due'", now.Add(-time.Minute))
	before = counter("Com_update")
	if err := h.CapabilityTick(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := counter("Com_update") - before; got != 1 {
		t.Fatalf("due commands: %d UPDATE statements, want 1", got)
	}
	for key, want := range map[string]string{"pending": "timeout", "not-due": "pending"} {
		var status string
		if err := p.QueryRowContext(t.Context(), "SELECT status FROM device_command WHERE request_key=?", key).Scan(&status); err != nil || status != want {
			t.Fatalf("%s: status=%s want=%s err=%v", key, status, want, err)
		}
	}
	mustExec(t, p, "UPDATE device SET old_id=NULL WHERE device_id=1")
	if err := h.CapabilityTick(t.Context()); err != nil {
		t.Fatal(err)
	}
	var status string
	if err := p.QueryRowContext(t.Context(), "SELECT status FROM device_command WHERE request_key='not-due'").Scan(&status); err != nil || status != "cancelled" {
		t.Fatalf("binding invalidation: status=%s err=%v", status, err)
	}
}
