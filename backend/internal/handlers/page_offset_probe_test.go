package handlers

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"

	"yihe-care/internal/db/dbtest"
	"yihe-care/internal/health"
	"yihe-care/internal/securestore"
)

// Diagnostic only. External parent strace observes .ibd write offsets; the
// traced run is not a latency benchmark. Same accepted row count per phase.
func TestPageOffsetProbeMySQL(t *testing.T) {
	if os.Getenv("RUN_PAGE_OFFSET_PROBE") != "1" {
		t.Skip("opt-in page offset trace")
	}
	p := dbtest.Fixture(t)
	ctx := health.WithExperimentalPackedSlab(t.Context())
	box, err := securestore.New(base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{8}, 32)))
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, p, "ALTER TABLE health_change MODIFY payload_cipher MEDIUMBLOB NULL")
	var schema string
	var pageSize uint64
	if err = p.QueryRowContext(ctx, "SELECT DATABASE(),@@innodb_page_size").Scan(&schema, &pageSize); err != nil {
		t.Fatal(err)
	}
	const owners = 8
	const batches = 24
	const size = 64
	at := time.Date(2026, 10, 23, 0, 0, 0, 0, time.UTC)
	for owner := 1; owner <= owners; owner++ {
		mustExec(t, p, "INSERT INTO oldperson(old_id,name) VALUES(?,?)", owner, fmt.Sprintf("trace-%d", owner))
		if _, err := health.Latest(ctx, p, int64(owner), box); err != nil {
			t.Fatal(err)
		}
	}
	save := func(owner, version int, fresh bool) {
		t.Helper()
		samples := make([]health.Sample, size)
		for i := range samples {
			id := fmt.Sprintf("probe-%d", i)
			ts := at.Add(time.Duration(i) * time.Second)
			v := int64(version)
			if fresh {
				id = fmt.Sprintf("fresh-%d-%d", version, i)
				ts = at.Add(time.Duration(version*size+i) * time.Second)
				v = 1
			}
			samples[i] = health.Sample{RecordID: id, Source: "watch", SourceDevice: "fixture", Metric: "heart_rate", Unit: "count/min", Start: ts, End: ts, Value: health.Number(72), Version: v}
		}
		batch, err := health.PrepareBatch(samples)
		if err != nil {
			t.Fatal(err)
		}
		tx, err := p.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if _, d, err := batch.SaveProtected(ctx, tx, health.Owner{OldID: int64(owner)}, box); err != nil || d != 0 {
			t.Fatal("write", d, err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	for owner := 1; owner <= owners; owner++ {
		save(owner, 1, false)
	}
	for _, phase := range []string{"revision", "fresh"} {
		mixedPhysicalDrain(t, p.DB, "before_"+phase)
		before := mixedTableFileBytes(t, p.DB)
		start := time.Now().UnixMicro()
		for round := 2; round < batches+2; round++ {
			for owner := 1; owner <= owners; owner++ {
				save(owner, round, phase == "fresh")
			}
		}
		mixedPhysicalDrain(t, p.DB, "after_"+phase)
		end := time.Now().UnixMicro()
		after := mixedTableFileBytes(t, p.DB)
		v, err := json.Marshal(map[string]any{"phase": phase, "schema": schema, "page_size": pageSize, "start_us": start, "end_us": end, "rows": owners * batches * size, "table_bytes": mixedFileDelta(before, after)})
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("PAGE_OFFSET_WINDOW %s", v)
	}
	var history, current int
	if err := p.QueryRowContext(ctx, "SELECT (SELECT COUNT(*) FROM health_change),(SELECT COUNT(*) FROM health_sample)").Scan(&history, &current); err != nil || history != owners*size*(1+2*batches) || current != owners*size*(1+batches) {
		t.Fatal("durable rows", history, current, err)
	}
	if err := health.VerifySampleReferenceIntegrity(ctx, p); err != nil {
		t.Fatal(err)
	}
}
