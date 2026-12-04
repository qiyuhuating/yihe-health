package health

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"testing"
	"time"
	"yihe-care/internal/securestore"
)

func TestTextHistorySlabIndependentEnvelopes(t *testing.T) {
	key := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{9}, 32))
	box, err := securestore.NewKeyring("active", map[string]string{"active": key}, key)
	if err != nil {
		t.Fatal(err)
	}
	owner := Owner{OldID: 1, Epoch: 7}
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
	args, buf, err := appendChangeRows(nil, owner, batch.input, events, box, historyText)
	if err != nil || buf == nil {
		t.Fatal("expected slab", err)
	}
	defer releaseHistoryBuffer(buf)
	for i := range events {
		c, ok := args[5*i+4].([]byte)
		if !ok || cap(c) != len(c) || len(c) == 0 || !bytes.HasPrefix(c, []byte(securestore.Prefix)) {
			t.Fatal("invalid span", i)
		}
		if args[5*i+3].(json.RawMessage) != nil {
			t.Fatal("plaintext SQL arg")
		}
		e := batch.input[i]
		raw, err := box.OpenEncodedBytes(c, changePayloadScope(e.revision, owner.OldID, e.id))
		if err != nil {
			t.Fatal(err)
		}
		sample, err := checkedHistorySample(raw, e.id, owner.OldID, e.revision)
		if err != nil || !bytes.Equal(sample, e.payload) {
			t.Fatal("wrong payload", i, err)
		}
	}
	first := args[4].([]byte)
	first[len(first)/2] ^= 1
	if _, err = box.OpenEncodedBytes(first, changePayloadScope(1, owner.OldID, batch.input[0].id)); err == nil {
		t.Fatal("tamper accepted")
	}
	for i := 1; i < len(events); i++ {
		if _, err = box.OpenEncodedBytes(args[5*i+4].([]byte), changePayloadScope(int64(i+1), owner.OldID, batch.input[i].id)); err != nil {
			t.Fatal("neighbor damaged", err)
		}
	}
}
