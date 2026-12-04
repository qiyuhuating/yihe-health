package health

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"testing"
	"time"

	"yihe-care/internal/securestore"
)

func TestPackedCipherSlabIndependentEnvelopes(t *testing.T) {
	box, err := securestore.New(base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{8}, 32)))
	if err != nil {
		t.Fatal(err)
	}
	owner := Owner{OldID: 1, Epoch: 1}
	samples := make([]Sample, 64)
	for i := range samples {
		at := time.Unix(int64(i+1), 0).UTC()
		samples[i] = Sample{RecordID: fmt.Sprint(i), Source: "watch", SourceDevice: "A", Metric: "heart_rate", Unit: "count/min", Value: new(float64(70)), Start: at, End: at, Version: 1}
	}
	batch, err := PrepareBatch(samples)
	if err != nil {
		t.Fatal(err)
	}
	batch.PrepareOwner(owner)
	events := make([]uint8, len(samples))
	for i := range events {
		events[i] = uint8(i)
		batch.input[i].revision = int64(i + 1)
	}
	args, buf, err := appendPackedSlabRows(nil, owner, batch.input, events, box)
	if err != nil {
		t.Fatal(err)
	}
	defer releaseHistoryBuffer(buf)
	if len(args) != len(events)*5 {
		t.Fatal("wrong number of arguments")
	}
	for i := range events {
		cipher := args[i*5+4].([]byte)
		if cap(cipher) != len(cipher) {
			t.Fatal("cipher slice can overwrite following envelope")
		}
		raw, err := box.OpenCompactBytes(string(cipher), changePayloadScope(int64(i+1), owner.OldID, batch.input[i].id), nil)
		if err != nil || !bytes.Equal(raw, packHistory(nil, owner, batch.input[i].payload)) {
			t.Fatal("independent envelope", i, err)
		}
	}
	first := args[4].([]byte)
	first[len(first)-1] ^= 1
	if _, err := box.OpenCompactBytes(string(first), changePayloadScope(1, owner.OldID, batch.input[0].id), nil); err == nil {
		t.Fatal("tampering accepted")
	}
	for i := 1; i < len(events); i++ {
		if _, err := box.OpenCompactBytes(string(args[i*5+4].([]byte)), changePayloadScope(int64(i+1), owner.OldID, batch.input[i].id), nil); err != nil {
			t.Fatal("neighbor overwritten", err)
		}
	}
}
