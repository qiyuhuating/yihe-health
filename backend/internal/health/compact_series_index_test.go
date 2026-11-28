package health

import (
	"strings"
	"testing"

	"yihe-care/internal/db/dbtest"
)

// A fixed-width, exact-byte series hash is only an index candidate. The
// original full-byte predicates remain the collision-proof authority.
func TestExperimentalCompactSeriesIndexMySQL(t *testing.T) {
	p := dbtest.Fixture(t)
	ctx := t.Context()
	exec := func(t *testing.T, query string, args ...any) {
		t.Helper()
		if _, err := p.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(t, "CREATE TABLE compact_index_probe LIKE health_sample")
	parts := []string{"source", "source_device", "metric", "semantics"}
	var fields []string
	for _, col := range parts {
		fields = append(fields, "REVERSE(UNHEX(LPAD(HEX(OCTET_LENGTH("+col+")),8,'0')))", "CAST("+col+" AS BINARY)")
	}
	exec(t, "ALTER TABLE compact_index_probe ADD COLUMN compact_series_key BINARY(32) GENERATED ALWAYS AS (UNHEX(SHA2(CONCAT("+strings.Join(fields, ",")+"),256))) VIRTUAL, ADD INDEX idx_compact_series(old_id,compact_series_key,deleted,sample_start)")
	digits := "(SELECT 0 n UNION ALL SELECT 1 UNION ALL SELECT 2 UNION ALL SELECT 3 UNION ALL SELECT 4 UNION ALL SELECT 5 UNION ALL SELECT 6 UNION ALL SELECT 7 UNION ALL SELECT 8 UNION ALL SELECT 9)"
	const nExpr = "(a.n*1000+b.n*100+c.n*10+d.n)"
	for _, distribution := range []string{"short", "long"} {
		t.Run(distribution, func(t *testing.T) {
			exec(t, "TRUNCATE TABLE compact_index_probe")
			source, device := "watch", "WATCH001"
			if distribution == "long" {
				source = strings.Repeat("来源", 60)
				device = strings.Repeat("device-α", 60)
			}
			exec(t, `INSERT INTO compact_index_probe(sample_id,old_id,device_id,epoch,version,revision,payload,source,source_device,metric,semantics,sample_start,sample_end,deleted)
SELECT UNHEX(SHA2(CONCAT('index-probe-',`+nExpr+`),256)),1,1,1,1,1+`+nExpr+`,'{}',?,?, 'heart_rate','instant',1+`+nExpr+`,1+`+nExpr+`,false
FROM `+digits+" a CROSS JOIN "+digits+" b CROSS JOIN "+digits+" c CROSS JOIN "+digits+" d", source, device)
			// Adversarial collation cases must remain distinct under full binary equality.
			exec(t, `INSERT INTO compact_index_probe(sample_id,old_id,device_id,epoch,version,revision,payload,source,source_device,metric,semantics,sample_start,sample_end,deleted)
VALUES(UNHEX(SHA2('trailing',256)),1,1,1,1,10001,'{}',?,?, 'heart_rate','instant',10001,10001,false)`, source, device+" ")
			key := latestKey(Sample{Source: source, SourceDevice: device, Metric: "heart_rate", Semantics: "instant"})
			var actual []byte
			if err := p.QueryRowContext(ctx, "SELECT compact_series_key FROM compact_index_probe WHERE revision=1").Scan(&actual); err != nil || string(actual) != string(key[:]) {
				t.Fatal("Go/SQL key mismatch", err)
			}
			filter := " BINARY source=BINARY ? AND BINARY source_device=BINARY ? AND BINARY metric=BINARY ? AND BINARY semantics=BINARY ?"
			var old, new int64
			if err := p.QueryRowContext(ctx, "SELECT MAX(sample_start) FROM compact_index_probe FORCE INDEX(idx_health_latest_recompute) WHERE old_id=1 AND source=? AND source_device=? AND metric=? AND semantics=? AND NOT deleted AND"+filter, source, device, "heart_rate", "instant", source, device, "heart_rate", "instant").Scan(&old); err != nil {
				t.Fatal(err)
			}
			if err := p.QueryRowContext(ctx, "SELECT MAX(sample_start) FROM compact_index_probe FORCE INDEX(idx_compact_series) WHERE old_id=1 AND compact_series_key=? AND NOT deleted AND"+filter, key[:], source, device, "heart_rate", "instant").Scan(&new); err != nil {
				t.Fatal(err)
			}
			if old != 10000 || new != old {
				t.Fatalf("query results differ: %d %d", old, new)
			}
			rows, err := p.QueryContext(ctx, "ANALYZE TABLE compact_index_probe")
			if err != nil {
				t.Fatal(err)
			}
			if err = rows.Close(); err != nil {
				t.Fatal(err)
			}
			// Persistent InnoDB index stats count pages, not physical device bytes.
			var before, after int64
			query := "SELECT stat_value FROM mysql.innodb_index_stats WHERE database_name=DATABASE() AND table_name='compact_index_probe' AND index_name=? AND stat_name='size'"
			for name, dest := range map[string]*int64{"idx_health_latest_recompute": &before, "idx_compact_series": &after} {
				if err := p.QueryRowContext(ctx, query, name).Scan(dest); err != nil {
					t.Fatal(err)
				}
			}
			t.Logf("COMPACT_INDEX distribution=%s old_pages=%d new_pages=%d rows=10001", distribution, before, after)
		})
	}
}
