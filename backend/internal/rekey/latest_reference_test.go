package rekey

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"yihe-care/internal/db/dbtest"
	"yihe-care/internal/health"
)

func TestLatestReferenceRotationMySQL(t *testing.T) {
	p := dbtest.Fixture(t)
	ctx := t.Context()
	old, current, retired, _ := boxes(t)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := p.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("ALTER TABLE health_change MODIFY payload_cipher MEDIUMBLOB NULL")
	exec("INSERT INTO oldperson(old_id,name) VALUES(1,'fixture')")
	mode := health.WithExperimentalLatestReference(health.WithExperimentalPackedSlab(ctx))
	if _, err := health.Latest(mode, p, 1, old); err != nil {
		t.Fatal(err)
	}
	samples := make([]health.Sample, 64)
	for i := range samples {
		at := time.Date(2026, 10, 22, 12, 0, i, 0, time.UTC)
		samples[i] = health.Sample{RecordID: at.Format(time.RFC3339), Source: "watch", SourceDevice: "A", Metric: "heart_rate", Unit: "count/min", Start: at, End: at, Value: health.Number(70), Version: 1}
	}
	batch, err := health.PrepareBatch(samples)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := p.BeginTx(mode, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, _, err = batch.SaveProtected(mode, tx, health.Owner{OldID: 1}, old); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	read := func(ctx context.Context, boxType string) []byte {
		t.Helper()
		box := old
		if boxType == "new" {
			box = retired
		}
		items, err := health.Latest(ctx, p, 1, box)
		if err != nil || len(items) != 1 {
			t.Fatal("latest read", err)
		}
		data, err := json.Marshal(items)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	before := read(ctx, "old")
	var marker int
	if err = p.QueryRowContext(ctx, "SELECT COUNT(*) FROM health_sample_latest WHERE payload_cipher=0x01").Scan(&marker); err != nil || marker != 1 {
		t.Fatal("latest reference", marker, err)
	}
	options := Options{Apply: true, BatchSize: 16, MaxRowsPerColumn: 1000}
	report, err := Run(ctx, p.DB, current, old, options)
	if err != nil || !report.EncryptedColumnsClean {
		t.Fatalf("rotation failed: stage=%s clean=%v err=%v", report.Stage, report.EncryptedColumnsClean, err)
	}
	if string(read(ctx, "new")) != string(before) {
		t.Fatal("latest value changed")
	}
	if err = health.VerifyLatestReferences(ctx, p.DB, retired); err != nil {
		t.Fatal(err)
	}
	if _, err = health.Latest(ctx, p, 1, old); err == nil {
		t.Fatal("old key still opens latest")
	}
	page, err := health.ListChanges(ctx, p, 1, 0, 100, retired)
	if err != nil || len(page.Items) != 64 {
		t.Fatal("rotated slab history", len(page.Items), err)
	}
	t.Log("LATEST_ROTATION 64 packed slab events authenticated after key retirement; latest marker unchanged")
}
