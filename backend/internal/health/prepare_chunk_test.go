package health

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
)

func TestPreparedPayloadChunksPreserveCanonicalOwnership(t *testing.T) {
	_, base := sampleBenchmarkInput()
	samples := make([]Sample, 200)
	for i := range samples {
		s := base
		s.RecordID = strconv.Itoa(i)
		s.Value = Number(float64(i))
		if i == 70 {
			s.Metadata = make(map[string]string, 32)
			for j := range 32 {
				s.Metadata[strconv.Itoa(j)] = strings.Repeat("x", 4096)
			}
		} else if i%11 == 0 {
			s.Metadata = map[string]string{"source": "\u4e2d\u6587\n<>&"}
		} else if i%13 == 0 {
			s.Deleted = true
			s.Value = nil
		}
		samples[i] = s
	}
	batch, err := PrepareBatch(samples)
	if err != nil {
		t.Fatal(err)
	}
	for i, s := range samples {
		normalized, err := s.Normalize()
		if err != nil {
			t.Fatal(err)
		}
		want, err := json.Marshal(normalized)
		if err != nil {
			t.Fatal(err)
		}
		got := batch.input[i].payload
		if !bytes.Equal(got, want) || cap(got) != len(got) {
			t.Fatal("payload mismatch or unbounded span", i, len(got), cap(got))
		}
	}
	// Appending to one capacity-limited record must never overwrite the
	// adjacent record. Keep a witness across mutation and a second batch.
	witness := bytes.Clone(batch.input[1].payload)
	_ = append(batch.input[0].payload, 'x')
	if !bytes.Equal(witness, batch.input[1].payload) {
		t.Fatal("adjacent payload changed")
	}
	if _, err = PrepareBatch(samples); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(witness, batch.input[1].payload) {
		t.Fatal("another request overwrote payload")
	}
}
