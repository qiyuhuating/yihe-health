package health

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"yihe-care/internal/db"
	"yihe-care/internal/db/dbtest"
)

// One logical restore drill for the combined experimental writer and index.
func TestFinalPhysicalStorageRestoreMySQL(t *testing.T) {
	if os.Getenv("TEST_LATEST_REFERENCE_RESTORE") != "1" {
		t.Skip("opt-in: requires isolated native MySQL backup tools")
	}
	p, box, samples := protectedWriteFixture(t)
	ctx := t.Context()
	for i := range samples {
		samples[i].Source = "w"
		if i%2 == 0 {
			samples[i].Source = strings.Repeat("设备-α", 20)
		}
	}
	if _, err := saveProtectedFixture(ctx, p, box, samples[:2]); err != nil {
		t.Fatal(err)
	}
	if _, err := Latest(ctx, p, 1, box); err != nil {
		t.Fatal(err)
	}
	for _, ddl := range []string{"ALTER TABLE health_change MODIFY payload_cipher MEDIUMBLOB NULL", ExperimentalHybridSeriesDDL()} {
		if _, err := p.ExecContext(ctx, ddl); err != nil {
			t.Fatal(err)
		}
	}
	mode := WithExperimentalHybridSeriesIndex(WithExperimentalLatestReference(WithExperimentalPackedSlab(ctx)))
	if _, err := saveProtectedFixture(mode, p, box, samples[2:]); err != nil {
		t.Fatal(err)
	}
	// A committed replay must neither append history nor change latest.
	if d, err := saveProtectedFixture(mode, p, box, samples); err != nil || d != len(samples) {
		t.Fatal("replay", d, err)
	}
	read := func(pool *db.Database, candidate bool) []byte {
		t.Helper()
		c := ctx
		if candidate {
			c = mode
		}
		if err := VerifySampleReferenceIntegrity(c, pool); err != nil {
			t.Fatal(err)
		}
		if err := VerifyLatestReferences(c, pool.DB, box); err != nil {
			t.Fatal(err)
		}
		page, err := ListChanges(c, pool, 1, 0, len(samples)+1, box)
		if err != nil || len(page.Items) != len(samples) || page.HasMore {
			t.Fatal("history", len(page.Items), err)
		}
		latest, err := Latest(c, pool, 1, box)
		if err != nil || len(latest) != 2 {
			t.Fatal("latest", len(latest), err)
		}
		var stats [][]Sample
		for _, sample := range samples[:2] {
			q := StatisticsQuery{Source: sample.Source, SourceDevice: sample.SourceDevice, Metric: sample.Metric, Semantics: "instant", From: samples[0].Start.Add(-time.Second), To: samples[len(samples)-1].End.Add(time.Second)}
			got, _, _, _, err := LoadStatisticsSamples(c, pool, 1, q, box, true)
			if err != nil || len(got) != len(samples)/2 {
				t.Fatal("statistics", len(got), err)
			}
			stats = append(stats, got)
		}
		v, err := json.Marshal(struct {
			History    []json.RawMessage
			Latest     []Record
			Statistics [][]Sample
		}{page.Items, latest, stats})
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	before := read(p, true)
	archive := dbtest.DumpMySQL(t, ctx, p)
	restored := dbtest.RestoreMySQLCopy(t, ctx, archive)
	if !bytes.Equal(before, read(restored, true)) {
		t.Fatal("restored data differs")
	}
	// Reverting the candidate index must preserve all logical data.
	if _, err := restored.ExecContext(ctx, "ALTER TABLE health_sample DROP INDEX idx_compact_series, DROP COLUMN compact_series_key, ADD INDEX idx_health_latest_recompute(old_id,source(64),source_device(64),metric,semantics,sample_start)"); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, read(restored, false)) {
		t.Fatal("index rollback changed logical data")
	}
	t.Logf("FINAL_STORAGE_RESTORE bytes=%d history=%d latest=2 stats=%d index_rollback=ok", len(archive), len(samples), len(samples))
}
