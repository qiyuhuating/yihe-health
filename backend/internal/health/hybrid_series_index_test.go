package health

import (
	"bytes"
	"strings"
	"testing"

	"yihe-care/internal/db/dbtest"
)

func TestHybridSeriesKeyExactShort(t *testing.T) {
	short := Sample{Source: "w", SourceDevice: "a", Metric: "heart_rate", Semantics: "instant"}
	key := hybridSeriesKey(short)
	if key[0] != 0 || len(key) >= 32 {
		t.Fatal("short key not compact", key)
	}
	a, b := short, short
	a.Source = "ab"
	a.SourceDevice = "c"
	b.Source = "a"
	b.SourceDevice = "bc"
	if bytes.Equal(hybridSeriesKey(a), hybridSeriesKey(b)) {
		t.Fatal("tuple boundary collision")
	}
	a = short
	a.SourceDevice += " "
	if bytes.Equal(key, hybridSeriesKey(a)) {
		t.Fatal("trailing byte lost")
	}
	a.SourceDevice = strings.Repeat("α", 64)
	h := hybridSeriesKey(a)
	digest := latestKey(a)
	if len(h) != 33 || h[0] != 1 || !bytes.Equal(h[1:], digest[:]) {
		t.Fatal("long key not tagged digest")
	}
}

func TestHybridSeriesMixedMySQL(t *testing.T) {
	p := dbtest.Fixture(t)
	ctx := t.Context()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := p.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE TABLE series_mixed_probe LIKE health_sample")
	ddl := strings.NewReplacer("ALTER TABLE health_sample ", "ALTER TABLE series_mixed_probe ", "DROP INDEX idx_health_latest_recompute, ", "", "compact_series_key", "hybrid_series_key", "idx_compact_series", "idx_hybrid_series").Replace(ExperimentalHybridSeriesDDL())
	exec(ddl)
	var parts []string
	for _, col := range []string{"source", "source_device", "metric", "semantics"} {
		parts = append(parts, "REVERSE(UNHEX(LPAD(HEX(OCTET_LENGTH("+col+")),8,'0')))", "CAST("+col+" AS BINARY)")
	}
	exec("ALTER TABLE series_mixed_probe ADD COLUMN compact_series_key BINARY(32) GENERATED ALWAYS AS (UNHEX(SHA2(CONCAT(" + strings.Join(parts, ",") + "),256))) VIRTUAL, ADD INDEX idx_compact_series(old_id,compact_series_key,deleted,sample_start)")
	digits := "(SELECT 0 n UNION ALL SELECT 1 UNION ALL SELECT 2 UNION ALL SELECT 3 UNION ALL SELECT 4 UNION ALL SELECT 5 UNION ALL SELECT 6 UNION ALL SELECT 7 UNION ALL SELECT 8 UNION ALL SELECT 9)"
	const n = "(a.n*1000+b.n*100+c.n*10+d.n)"
	long := strings.Repeat("设备-α", 60)
	for _, distribution := range []struct {
		name     string
		shortPct int
	}{{"short", 100}, {"mixed", 50}, {"long", 0}} {
		t.Run(distribution.name, func(t *testing.T) {
			exec("TRUNCATE TABLE series_mixed_probe")
			exec(`INSERT INTO series_mixed_probe(sample_id,old_id,device_id,epoch,version,revision,payload,source,source_device,metric,semantics,sample_start,sample_end,deleted)
SELECT UNHEX(SHA2(CONCAT('mixed-series',`+n+`),256)),1,1,1,1,1+`+n+`,'{}','w',IF(MOD(`+n+`,100)<?,CONCAT('d',MOD(`+n+`,10)),CONCAT(?,MOD(`+n+`,10))),'heart_rate','instant',1+`+n+`,1+`+n+`,false
FROM `+digits+" a CROSS JOIN "+digits+" b CROSS JOIN "+digits+" c CROSS JOIN "+digits+" d", distribution.shortPct, long)
			rows, err := p.QueryContext(ctx, "SELECT DISTINCT source,source_device,metric,semantics,hybrid_series_key,compact_series_key FROM series_mixed_probe")
			if err != nil {
				t.Fatal(err)
			}
			for rows.Next() {
				var s Sample
				var hk, ck []byte
				if err := rows.Scan(&s.Source, &s.SourceDevice, &s.Metric, &s.Semantics, &hk, &ck); err != nil {
					t.Fatal(err)
				}
				h := latestKey(s)
				if !bytes.Equal(hk, hybridSeriesKey(s)) || !bytes.Equal(ck, h[:]) {
					t.Fatal("SQL/Go key mismatch")
				}
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			rows.Close()
			rows, err = p.QueryContext(ctx, "ANALYZE TABLE series_mixed_probe")
			if err != nil {
				t.Fatal(err)
			}
			rows.Close()
			var old, hash, hybrid int64
			for k, v := range map[string]*int64{"idx_health_latest_recompute": &old, "idx_compact_series": &hash, "idx_hybrid_series": &hybrid} {
				if err := p.QueryRowContext(ctx, "SELECT stat_value FROM mysql.innodb_index_stats WHERE database_name=DATABASE() AND table_name='series_mixed_probe' AND index_name=? AND stat_name='size'", k).Scan(v); err != nil {
					t.Fatal(err)
				}
			}
			var avg float64
			if err := p.QueryRowContext(ctx, "SELECT AVG(OCTET_LENGTH(hybrid_series_key)) FROM series_mixed_probe").Scan(&avg); err != nil {
				t.Fatal(err)
			}
			t.Logf("HYBRID_INDEX distribution=%s old_pages=%d hash_pages=%d hybrid_pages=%d avg_key_bytes=%.2f", distribution.name, old, hash, hybrid, avg)
		})
	}
}
