package health

import (
	"bytes"
	"context"
	"slices"
)

type pageLocalityKey struct{}

// Experimental only: reorder the final distinct sample upsert, not the event
// stream, revision allocation, authorization or latest winner selection.
func WithExperimentalPageLocality(ctx context.Context) context.Context {
	return context.WithValue(ctx, pageLocalityKey{}, true)
}

func pageLocalityOrder(ctx context.Context, input []preparedSample, final []uint8) []uint8 {
	enabled, _ := ctx.Value(pageLocalityKey{}).(bool)
	if !enabled || len(final) < 2 {
		return final
	}
	var scratch [200]uint8
	ordered := append(scratch[:0], final...)
	slices.SortFunc(ordered, func(a, b uint8) int { return bytes.Compare(input[a].key[:], input[b].key[:]) })
	return ordered
}
