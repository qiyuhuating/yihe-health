package health

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

// Removing an index that changes every revision is only useful when actual
// reads remain bounded. Invisible indexes test read plans without modifying
// persisted content or weakening unique revision/rule-window constraints.
func TestOwnerRevisionIndexReadMySQL(t *testing.T) {
	p, box, samples := protectedWriteFixture(t)
	ctx := WithExperimentalPackedSlab(t.Context())
	if _, err := p.ExecContext(ctx, "ALTER TABLE health_change MODIFY payload_cipher MEDIUMBLOB NULL"); err != nil {
		t.Fatal(err)
	}
	at := samples[0].Start
	for batch := range 48 {
		for i := range samples {
			n := batch*len(samples) + i
			samples[i].RecordID = fmt.Sprint(n)
			samples[i].Start = at.Add(time.Duration(n) * time.Second)
			samples[i].End = samples[i].Start
			samples[i].SourceDevice = "dense"
			if n%32 == 0 {
				samples[i].SourceDevice = "sparse"
			}
		}
		if _, err := saveProtectedFixture(ctx, p, box, samples); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := p.ExecContext(ctx, "ANALYZE TABLE health_sample"); err != nil {
		t.Fatal(err)
	}
	conn, err := p.DB.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	counters := func() map[string]uint64 {
		t.Helper()
		rows, err := conn.QueryContext(ctx, "SHOW SESSION STATUS WHERE Variable_name IN ('Handler_read_key','Handler_read_next','Handler_read_prev','Handler_read_rnd','Handler_read_rnd_next','Sort_rows')")
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		out := map[string]uint64{}
		for rows.Next() {
			var k string
			var v uint64
			if err := rows.Scan(&k, &v); err != nil {
				t.Fatal(err)
			}
			out[k] = v
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return out
	}
	type result struct {
		raw   []byte
		reads map[string]uint64
	}
	query := func(q StatisticsQuery) result {
		t.Helper()
		before := counters()
		start := time.Now()
		got, ids, n, _, err := LoadStatisticsSamples(ctx, conn, 1, q, box, true)
		elapsed := time.Since(start)
		if err != nil || len(got) != len(ids) || len(got) != n {
			t.Fatal("statistics", n, err)
		}
		after := counters()
		for k, v := range before {
			after[k] -= v
		}
		raw, err := json.Marshal(ids)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("OWNER_INDEX_QUERY source=%s span=%s rows=%d elapsed_us=%d reads=%v", q.SourceDevice, q.To.Sub(q.From), n, elapsed.Microseconds(), after)
		return result{raw, after}
	}
	queries := []StatisticsQuery{{Source: "watch", SourceDevice: "dense", Metric: "heart_rate", Semantics: "instant", From: at, To: at.Add(6144 * time.Second)}, {Source: "watch", SourceDevice: "sparse", Metric: "heart_rate", Semantics: "instant", From: at, To: at.Add(6144 * time.Second)}, {Source: "watch", SourceDevice: "dense", Metric: "heart_rate", Semantics: "instant", From: at.Add(6000 * time.Second), To: at.Add(6144 * time.Second)}}
	baseline := make([]result, len(queries))
	for i, q := range queries {
		baseline[i] = query(q)
	}
	if _, err := conn.ExecContext(ctx, "ALTER TABLE health_sample ALTER INDEX idx_health_owner INVISIBLE"); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := conn.ExecContext(ctx, "ALTER TABLE health_sample ALTER INDEX idx_health_owner VISIBLE"); err != nil && err != sql.ErrConnDone {
			t.Error(err)
		}
	}()
	for i, q := range queries {
		after := query(q)
		if !bytes.Equal(after.raw, baseline[i].raw) {
			t.Fatal("invisible index changed output", i)
		}
	}
}
