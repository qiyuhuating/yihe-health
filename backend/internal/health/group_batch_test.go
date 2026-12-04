package health

import (
	"strconv"
	"strings"
	"testing"
)

func TestGroupWorkUnitsAndJoin(t *testing.T) {
	_, base := sampleBenchmarkInput()
	samples := make([]Sample, 64)
	for i := range samples {
		samples[i] = base
		samples[i].RecordID = strconv.Itoa(i)
	}
	first, err := PrepareBatch(samples)
	if err != nil {
		t.Fatal(err)
	}
	for i := range samples {
		samples[i].Version++
	}
	second, err := PrepareBatch(samples)
	if err != nil {
		t.Fatal(err)
	}
	joined, ok := JoinFreshBatches(&first, &second)
	if !ok {
		t.Fatal("matching prepared batches declined")
	}
	for _, batch := range []*PreparedBatch{&first, &second, &joined} {
		size := 0
		for _, item := range batch.input {
			size += len(item.payload)
		}
		if got, want := batch.GroupWorkUnits(), len(batch.input)+(size+255)/256; got != want {
			t.Fatalf("group units=%d want=%d", got, want)
		}
	}
	// Oversized canonical payloads remain ineligible even if every identity
	// overlaps. PrepareBatch owns the size, not a caller-provided estimate.
	metadata := map[string]string{"a": strings.Repeat("x", 4096), "b": strings.Repeat("y", 4096)}
	for i := range samples {
		samples[i].Metadata = metadata
	}
	large, err := PrepareBatch(samples)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := JoinFreshBatches(&large, &large); ok {
		t.Fatal("oversized combined payload admitted")
	}
}

var workUnitsSink int

func BenchmarkGroupWorkUnits(b *testing.B) {
	_, base := sampleBenchmarkInput()
	samples := make([]Sample, 128)
	for i := range samples {
		samples[i] = base
		samples[i].RecordID = strconv.Itoa(i)
	}
	batch, err := PrepareBatch(samples)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		workUnitsSink = batch.GroupWorkUnits()
	}
}
