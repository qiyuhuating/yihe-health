package health

import (
	"strconv"
	"testing"
)

func BenchmarkBatchSelectionSlots(b *testing.B) {
	_, base := sampleBenchmarkInput()
	samples := make([]Sample, 128)
	for i := range samples {
		samples[i] = base
		samples[i].RecordID = strconv.Itoa(i)
		samples[i].Version = 2
	}
	batch, err := PrepareBatch(samples)
	if err != nil {
		b.Fatal(err)
	}
	batch.PrepareOwner(Owner{OldID: 1})
	b.ReportAllocs()
	for b.Loop() {
		previous := make([]storedSample, len(batch.input))
		slots := make(map[[32]byte]uint8, len(batch.input))
		for i, item := range batch.input {
			previous[i] = storedSample{version: 1, revision: 1, exists: true}
			slots[item.key] = uint8(i + 1)
		}
		result, err := selectBatch(batch.input, previous, slots)
		if err != nil || len(result.events) != 128 || len(result.final) != 128 {
			b.Fatal("selection", err)
		}
	}
}
