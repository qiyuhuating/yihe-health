package health

import (
	"fmt"
	"testing"
)

func TestBatchIdentityMetricSuffixParity(t *testing.T) {
	device := int64(42)
	for _, owner := range []Owner{{OldID: 1, Epoch: 7}, {OldID: 1, Epoch: 8, DeviceID: &device}} {
		fields := []string{"heart_rate", "heart_rate", "steps", "\\\"escape", "\\\"escape", "\u2028", "", string([]byte{0xff}), "heart_rate"}
		input := make([]preparedSample, len(fields))
		for i, metric := range fields {
			input[i].sample = Sample{Source: "watch", SourceDevice: fmt.Sprint(i / 3), RecordID: fmt.Sprint(i), Metric: metric}
			input[i].revision = 42
		}
		assignBatchIdentities(owner, input)
		for i, p := range input {
			if p.id != referenceIdentity(owner, p.sample) || p.key != identityHash(owner, p.sample) || p.revision != 0 {
				t.Fatal("batch identity differs", i)
			}
		}
	}
}

func BenchmarkBatchIdentityMetricSuffix(b *testing.B) {
	for _, mixed := range []bool{false, true} {
		b.Run(fmt.Sprintf("mixed=%v", mixed), func(b *testing.B) {
			input := make([]preparedSample, 128)
			for i := range input {
				metric := "heart_rate"
				if mixed && i%2 == 1 {
					metric = "steps"
				}
				input[i].sample = Sample{Source: "watch", SourceDevice: "WATCH001", RecordID: fmt.Sprint(i), Metric: metric}
			}
			device := int64(42)
			owner := Owner{OldID: 1, Epoch: 7, DeviceID: &device}
			b.ReportAllocs()
			for b.Loop() {
				assignBatchIdentities(owner, input)
			}
		})
	}
}
