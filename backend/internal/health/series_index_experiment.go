package health

import "context"

type seriesIndexKey struct{}

// WithExperimentalSeriesIndex requires the candidate virtual column and index
// on the isolated fixture. It is never enabled by production configuration.
func WithExperimentalSeriesIndex(ctx context.Context) context.Context {
	return context.WithValue(ctx, seriesIndexKey{}, true)
}

const legacySeriesFilter = "source=? AND source_device=? AND metric=? AND semantics=? AND BINARY source=BINARY ? AND BINARY source_device=BINARY ? AND BINARY metric=BINARY ? AND BINARY semantics=BINARY ?"
const compactSeriesFilter = "compact_series_key=? AND BINARY source=BINARY ? AND BINARY source_device=BINARY ? AND BINARY metric=BINARY ? AND BINARY semantics=BINARY ?"

// Full byte comparisons remain authoritative even if hashes collide.
func exactSeriesFilter(ctx context.Context, s Sample) (string, []any) {
	exact := []any{s.Source, s.SourceDevice, s.Metric, s.Semantics}
	if enabled, _ := ctx.Value(seriesIndexKey{}).(bool); enabled {
		hash := latestKey(s)
		return compactSeriesFilter, append([]any{hash[:]}, exact...)
	}
	return legacySeriesFilter, append(exact, exact...)
}
