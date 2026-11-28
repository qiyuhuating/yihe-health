package health

import (
	"context"
	"strings"
)

type seriesIndexKey struct{}
type seriesIndexMode uint8

const (
	seriesHash seriesIndexMode = iota + 1
	seriesHybrid
)

// WithExperimentalSeriesIndex requires the candidate virtual column and index
// on the isolated fixture. It is never enabled by production configuration.
func WithExperimentalSeriesIndex(ctx context.Context) context.Context {
	return context.WithValue(ctx, seriesIndexKey{}, seriesHash)
}

// WithExperimentalHybridSeriesIndex selects a tagged exact-short/hash-long key.
func WithExperimentalHybridSeriesIndex(ctx context.Context) context.Context {
	return context.WithValue(ctx, seriesIndexKey{}, seriesHybrid)
}

// Keep short keys injective, never larger than 32 bytes including the tag.
// Longer keys use the existing exact-byte tuple digest; full predicates remain.
func hybridSeriesKey(s Sample) []byte {
	parts := [...]string{s.Source, s.SourceDevice, s.Metric, s.Semantics}
	size := 1 + len(parts)
	for _, p := range parts {
		size += len(p)
	}
	if size <= 32 {
		key := make([]byte, 1, size)
		for _, p := range parts {
			key = append(key, byte(len(p)))
			key = append(key, p...)
		}
		return key
	}
	h := latestKey(s)
	return append([]byte{1}, h[:]...)
}

// ExperimentalHybridSeriesDDL is used only on disposable fixture schemas.
// The SQL length prefix for long keys matches latestKey's little-endian u32.
func ExperimentalHybridSeriesDDL() string {
	columns := []string{"source", "source_device", "metric", "semantics"}
	var sizes, short, long []string
	for _, col := range columns {
		n := "OCTET_LENGTH(" + col + ")"
		raw := "CAST(" + col + " AS BINARY)"
		sizes = append(sizes, n)
		short = append(short, "CHAR("+n+" USING binary)", raw)
		long = append(long, "REVERSE(UNHEX(LPAD(HEX("+n+"),8,'0')))", raw)
	}
	expression := "CASE WHEN " + strings.Join(sizes, "+") + "<=27 THEN CONCAT(0x00," + strings.Join(short, ",") + ") ELSE CONCAT(0x01,UNHEX(SHA2(CONCAT(" + strings.Join(long, ",") + "),256))) END"
	return "ALTER TABLE health_sample ADD COLUMN compact_series_key VARBINARY(33) GENERATED ALWAYS AS (" + expression + ") VIRTUAL, DROP INDEX idx_health_latest_recompute, ADD INDEX idx_compact_series(old_id,compact_series_key,deleted,sample_start)"
}

const legacySeriesFilter = "source=? AND source_device=? AND metric=? AND semantics=? AND BINARY source=BINARY ? AND BINARY source_device=BINARY ? AND BINARY metric=BINARY ? AND BINARY semantics=BINARY ?"
const compactSeriesFilter = "compact_series_key=? AND BINARY source=BINARY ? AND BINARY source_device=BINARY ? AND BINARY metric=BINARY ? AND BINARY semantics=BINARY ?"

// Full byte comparisons remain authoritative even if hashes collide.
func exactSeriesFilter(ctx context.Context, s Sample) (string, []any) {
	exact := []any{s.Source, s.SourceDevice, s.Metric, s.Semantics}
	mode, _ := ctx.Value(seriesIndexKey{}).(seriesIndexMode)
	if mode == seriesHybrid {
		return compactSeriesFilter, append([]any{hybridSeriesKey(s)}, exact...)
	}
	if mode == seriesHash {
		hash := latestKey(s)
		return compactSeriesFilter, append([]any{hash[:]}, exact...)
	}
	return legacySeriesFilter, append(exact, exact...)
}
