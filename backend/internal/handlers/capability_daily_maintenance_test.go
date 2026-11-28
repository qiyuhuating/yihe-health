package handlers

import (
	"fmt"
	"testing"

	"yihe-care/internal/db/dbtest"
	"yihe-care/internal/health"
)

func TestCapabilityDailyOwnerBatches(t *testing.T) {
	p := dbtest.Fixture(t)
	h := testHandler(t, p)
	ctx := t.Context()
	mustExec(t, p, "INSERT INTO oldperson(old_id,name) VALUES(1,'owner one'),(2,'owner two')")
	for _, owner := range []int64{1, 2} {
		tx, err := p.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = health.LockOwner(ctx, tx, owner); err != nil {
			tx.Rollback()
			t.Fatal(err)
		}
		if err = tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	// More than one batch for owner 1, interleaved with owner 2.
	for i := range 8 {
		owner := int64(1)
		if i%3 == 1 {
			owner = 2
		}
		k := health.DailyKey{OldID: owner, Source: "watch", SourceDevice: "A", Metric: "heart_rate", Semantics: "instant", Day: fmt.Sprintf("2026-10-%02d", 1+i)}
		mustExec(t, p, "INSERT INTO metric_daily(cache_key,old_id,source,source_device,metric,semantics,record_day,offset_minutes) VALUES(?,?,?,?,?,?,?,?)", k.ID(), k.OldID, k.Source, k.SourceDevice, k.Metric, k.Semantics, k.Day, k.OffsetMinutes)
	}
	if err := h.CapabilityTick(ctx); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := p.QueryRowContext(ctx, "SELECT COUNT(*) FROM metric_daily d JOIN health_owner_clock c ON c.old_id=d.old_id WHERE d.dirty=false AND d.computed_revision=c.revision AND d.result_cipher IS NOT NULL").Scan(&count); err != nil || count != 8 {
		t.Fatal("unpublished daily projections", count, err)
	}
	// A subsequent idle pass must retain all eight publications.
	if err := h.CapabilityTick(ctx); err != nil {
		t.Fatal(err)
	}
	if err := p.QueryRowContext(ctx, "SELECT COUNT(*) FROM metric_daily WHERE dirty=true").Scan(&count); err != nil || count != 0 {
		t.Fatal("unexpected dirty projections", count, err)
	}
}
