package health

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"
)

func TestExperimentalCompactHistoryMySQL(t *testing.T) {
	p, box, samples := protectedWriteFixture(t)
	ctx := t.Context()
	a := samples[0]
	if _, err := saveProtectedFixture(ctx, p, box, []Sample{a}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.ExecContext(ctx, "ALTER TABLE health_change MODIFY payload_cipher MEDIUMBLOB NULL"); err != nil {
		t.Fatal(err)
	}
	compact := WithExperimentalCompactHistory(ctx)
	if d, err := saveProtectedFixture(compact, p, box, []Sample{a}); err != nil || d != 1 {
		t.Fatal("legacy replay", d, err)
	}
	a.Version++
	if d, err := saveProtectedFixture(compact, p, box, []Sample{a}); err != nil || d != 0 {
		t.Fatal("new compact write", d, err)
	}
	if d, err := saveProtectedFixture(compact, p, box, []Sample{a}); err != nil || d != 1 {
		t.Fatal("compact replay", d, err)
	}
	a.Version++
	packed := WithExperimentalPackedHistory(ctx)
	if d, err := saveProtectedFixture(packed, p, box, []Sample{a}); err != nil || d != 0 {
		t.Fatal("packed write", d, err)
	}
	if d, err := saveProtectedFixture(packed, p, box, []Sample{a}); err != nil || d != 1 {
		t.Fatal("packed replay", d, err)
	}
	conflict := a
	conflict.Value = new(float64(110))
	if _, err := saveProtectedFixture(packed, p, box, []Sample{conflict}); !errors.Is(err, ErrConflict) {
		t.Fatal("conflict", err)
	}
	page, err := ListChanges(ctx, p, 1, 0, 10, box)
	if err != nil || len(page.Items) != 3 {
		t.Fatal("mixed history", err, len(page.Items))
	}
	var record Record
	if err = json.Unmarshal(page.Items[2], &record); err != nil || record.Sample.Version != a.Version {
		t.Fatal("wrong history", err)
	}
	var cipher string
	var rev int64
	if err = p.QueryRowContext(ctx, "SELECT revision,"+SampleCipherSQL+" FROM health_sample LIMIT 1").Scan(&rev, &cipher); err != nil {
		t.Fatal(err)
	}
	got, err := (ProjectionPayload{Cipher: &cipher}).OpenSample(box, record.SampleID, 1, rev)
	want, _ := json.Marshal(record.Sample)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatal("reference resolution", err)
	}
	if err = VerifySampleReferenceIntegrity(ctx, p); err != nil {
		t.Fatal(err)
	}
	if _, err = p.ExecContext(ctx, "UPDATE health_change SET payload_cipher=CONCAT(LEFT(payload_cipher,OCTET_LENGTH(payload_cipher)-1),CHAR(ASCII(RIGHT(payload_cipher,1)) ^ 1 USING binary)) WHERE revision=?", rev); err != nil {
		t.Fatal(err)
	}
	a.Version++
	if _, err = saveProtectedFixture(compact, p, box, []Sample{a}); err == nil {
		t.Fatal("accepted corrupt obsolete history")
	}
	if _, err = ListChanges(ctx, p, 1, 0, 10, box); err == nil {
		t.Fatal("accepted corrupt history")
	}
	var n int
	if err = p.QueryRowContext(ctx, "SELECT COUNT(*) FROM health_change").Scan(&n); err != nil || n != 3 {
		t.Fatal("failed transaction changed history", n, err)
	}
}

func TestPackedHistoryLayout(t *testing.T) {
	id := Digest([]byte("test"))
	raw := []byte(`{"recordId":"a","version":1}`)
	device := int64(281474976710656)
	for _, owner := range []Owner{{OldID: 12, Epoch: 9}, {OldID: 12, DeviceID: &device, Epoch: 300}} {
		packed := packHistory(nil, owner, raw)
		expanded, err := expandPackedHistory(packed, changePayloadScope(77, owner.OldID, id))
		if err != nil {
			t.Fatal(err)
		}
		var record struct {
			SampleID       string
			OldID          int64
			DeviceID       *int64
			Revision       int64
			BindingVersion int64
			Sample         json.RawMessage
		}
		if err = json.Unmarshal(expanded, &record); err != nil || record.SampleID != id || record.OldID != owner.OldID || record.Revision != 77 || record.BindingVersion != owner.Epoch || !bytes.Equal(record.Sample, raw) {
			t.Fatal("expanded record", err)
		}
		if (record.DeviceID == nil) != (owner.DeviceID == nil) || (record.DeviceID != nil && *record.DeviceID != *owner.DeviceID) {
			t.Fatal("device identity")
		}
		if len(packed) >= len(expanded) {
			t.Fatal("packed not smaller")
		}
		for _, bad := range [][]byte{packed[:2], {3, 2, 0, '{', '}'}, {3, 0, 128}, {3, 0, 0, '[', ']'}} {
			if _, _, _, err := unpackHistory(bad); err == nil {
				t.Fatal("invalid packed accepted")
			}
		}
	}
}

func TestPackedHistoryOversizeRejected(t *testing.T) {
	sample := append([]byte{'{', '"', 'x', '"', ':', '"'}, bytes.Repeat([]byte{'a'}, 1<<24)...)
	sample = append(sample, '"', '}')
	owner := Owner{OldID: 12, Epoch: 9}
	packed := packHistory(nil, owner, sample)
	if _, err := expandPackedHistory(packed, changePayloadScope(77, owner.OldID, Digest([]byte("test")))); err == nil {
		t.Fatal("accepted oversized packed history")
	}
}
