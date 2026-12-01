package health

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"testing"
	"time"

	"yihe-care/internal/securestore"
)

func BenchmarkHistoryEncoding(b *testing.B) {
	box, err := securestore.New(base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{8}, 32)))
	if err != nil {
		b.Fatal(err)
	}
	dev := int64(42)
	owner := Owner{OldID: 123, DeviceID: &dev, Epoch: 7}
	samples := make([]Sample, 64)
	at := time.Date(2026, 10, 22, 12, 0, 0, 0, time.UTC)
	for i := range samples {
		ts := at.Add(time.Duration(i) * time.Second)
		samples[i] = Sample{RecordID: fmt.Sprintf("health-%06d", i), Source: "watch", SourceDevice: "WATCH001", Metric: "heart_rate", Unit: "count/min", Value: Number(float64(60 + i%31)), Start: ts, End: ts, Version: 1}
	}
	batch, err := PrepareBatch(samples)
	if err != nil {
		b.Fatal(err)
	}
	batch.PrepareOwner(owner)
	events := make([]uint8, len(samples))
	for i := range events {
		events[i] = uint8(i)
		batch.input[i].revision = int64(i + 1)
	}
	for _, mode := range []struct {
		name     string
		encoding historyEncoding
	}{{"text", historyText}, {"binary", historyBinary}, {"packed", historyPacked}, {"slab", historyPackedSlab}} {
		b.Run(mode.name, func(b *testing.B) {
			args := make([]any, 0, len(samples)*5)
			b.ReportAllocs()
			total := 0
			for b.Loop() {
				got, buf, err := appendChangeRows(args[:0], owner, batch.input, events, box, mode.encoding)
				if err != nil {
					b.Fatal(err)
				}
				total = 0
				for i := 4; i < len(got); i += 5 {
					switch v := got[i].(type) {
					case *string:
						total += len(*v)
					case []byte:
						total += len(v)
					default:
						b.Fatal("missing encrypted argument")
					}
				}
				clear(got)
				releaseHistoryBuffer(buf)
			}
			b.ReportMetric(float64(total)/float64(len(samples)), "cipher-B/sample")
		})
	}
}
