package health

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestExperimentalSeriesIndexQueriesMySQL(t *testing.T) {
	for _, hybrid := range []bool{false, true} {
		name := "hash"
		if hybrid {
			name = "hybrid"
		}
		t.Run(name, func(t *testing.T) { testSeriesIndexQueries(t, hybrid) })
	}
}
func testSeriesIndexQueries(t *testing.T, hybrid bool) {
	p, box, samples := protectedWriteFixture(t)
	ctx := t.Context()
	candidate := WithExperimentalSeriesIndex
	if hybrid {
		candidate = WithExperimentalHybridSeriesIndex
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := p.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("ALTER TABLE health_change MODIFY payload_cipher MEDIUMBLOB NULL")
	// Long exact identities exercise the wide-prefix replacement; the decoy
	// differs after the prefix and must never contribute to a requested series.
	a, b, decoy := samples[0], samples[1], samples[2]
	a.SourceDevice = strings.Repeat("device-α", 60)
	b.SourceDevice = a.SourceDevice
	decoy.SourceDevice = a.SourceDevice + "different"
	if _, err := saveProtectedFixture(WithExperimentalPackedHistory(ctx), p, box, []Sample{a, b, decoy}); err != nil {
		t.Fatal(err)
	}
	q := StatisticsQuery{Source: a.Source, SourceDevice: a.SourceDevice, Metric: a.Metric, Semantics: "instant", From: a.Start.Add(-time.Hour), To: a.End.Add(time.Hour)}
	key := DailyKey{OldID: 1, Source: q.Source, SourceDevice: q.SourceDevice, Metric: q.Metric, Semantics: q.Semantics, Day: a.Start.UTC().Format("2006-01-02")}
	stats := func(mode bool) []byte {
		t.Helper()
		c := ctx
		if mode {
			c = candidate(c)
		}
		got, ids, n, _, err := LoadStatisticsSamples(c, p, 1, q, box, true)
		if err != nil || len(got) != 2 || len(ids) != 2 || n != 2 {
			t.Fatal("statistics query", n, err)
		}
		raw, err := json.Marshal(got)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	daily := func(mode bool) []byte {
		t.Helper()
		c := ctx
		if mode {
			c = candidate(c)
		}
		tx, err := p.BeginTx(c, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		id := key.ID()
		v, msg, err := computeDaily(c, tx, id, key, 3, box)
		if err != nil || msg != "" {
			t.Fatal("daily computation", msg, err)
		}
		raw, err := v.OpenDailyResult(box, id, 3)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	beforeStats, beforeDaily := stats(false), daily(false)
	if _, err := Latest(ctx, p, 1, box); err != nil {
		t.Fatal(err)
	}
	parts := []string{"source", "source_device", "metric", "semantics"}
	var fields []string
	for _, col := range parts {
		fields = append(fields, "REVERSE(UNHEX(LPAD(HEX(OCTET_LENGTH("+col+")),8,'0')))", "CAST("+col+" AS BINARY)")
	}
	if hybrid {
		exec(ExperimentalHybridSeriesDDL())
	} else {
		exec("ALTER TABLE health_sample ADD COLUMN compact_series_key BINARY(32) GENERATED ALWAYS AS (UNHEX(SHA2(CONCAT(" + strings.Join(fields, ",") + "),256))) VIRTUAL, DROP INDEX idx_health_latest_recompute, ADD INDEX idx_compact_series(old_id,compact_series_key,deleted,sample_start)")
	}
	if !bytes.Equal(stats(true), beforeStats) || !bytes.Equal(daily(true), beforeDaily) {
		t.Fatal("compact index changed query results")
	}
	// Force the real latest recomputation after deleting the winning revision.
	b.Version++
	b.Deleted = true
	b.Value = nil
	mode := candidate(WithExperimentalPackedHistory(ctx))
	if _, err := saveProtectedFixture(mode, p, box, []Sample{b}); err != nil {
		t.Fatal(err)
	}
	items, err := Latest(ctx, p, 1, box)
	if err != nil || len(items) != 2 {
		t.Fatal("latest recomputation", err)
	}
	for _, v := range items {
		if v.Sample.SourceDevice == a.SourceDevice && v.Sample.RecordID != a.RecordID {
			t.Fatal("latest winner changed")
		}
	}
	t.Log("SERIES_QUERY exact statistics, daily and latest fallback passed with original index removed")
}
