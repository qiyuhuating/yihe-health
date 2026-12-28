package health

import (
	"encoding/base64"
	"encoding/json"
	"strconv"
	"testing"
	"time"

	fastjson "github.com/goccy/go-json"

	"yihe-care/internal/securestore"
)

func TestStatisticsReadOwnershipMySQL(t *testing.T) {
	p, box, samples := protectedWriteFixture(t)
	ctx := t.Context()
	for i := range samples {
		samples[i].Metadata = map[string]string{"sensor": strconv.Itoa(i)}
	}
	if _, err := saveProtectedFixture(ctx, p, box, samples[:1]); err != nil {
		t.Fatal(err)
	}
	after, err := StatisticsRevision(ctx, p, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := saveProtectedFixture(ctx, p, box, samples[1:64]); err != nil {
		t.Fatal(err)
	}
	if _, err := saveProtectedFixture(ctx, p, nil, samples[64:]); err != nil {
		t.Fatal(err)
	}
	through, err := StatisticsRevision(ctx, p, 1)
	if err != nil {
		t.Fatal(err)
	}
	query := StatisticsQuery{Source: "watch", SourceDevice: "A", Metric: "heart_rate", Semantics: "instant", From: samples[0].Start, To: samples[127].Start.Add(time.Second)}
	check := func(s Sample, i int) {
		t.Helper()
		want := samples[i]
		if s.RecordID != want.RecordID || s.Metadata["sensor"] != strconv.Itoa(i) || s.Value == nil || *s.Value != *want.Value || !s.Start.Equal(want.Start) {
			t.Fatalf("decoded sample ownership changed at %d: %+v", i, s)
		}
	}
	for _, collect := range []bool{false, true} {
		got, ids, n, _, err := LoadStatisticsSamples(ctx, p, 1, query, box, collect)
		if err != nil || n != 128 || len(got) != 128 || (collect && len(ids) != 128) || (!collect && len(ids) != 0) {
			t.Fatalf("statistics: %d %d %d %v", len(got), len(ids), n, err)
		}
		for i, s := range got {
			check(s, i)
			if collect && ids[i] != identityDigest(Owner{OldID: 1}, samples[i]) {
				t.Fatal("sample identity", i)
			}
		}
	}
	changes, err := StatisticsChanges(ctx, p, 1, after, through, box)
	if err != nil || len(changes) != 127 {
		t.Fatalf("changes: %d %v", len(changes), err)
	}
	for i, r := range changes {
		check(r.Sample, i+1)
		if r.OldID != 1 || r.SampleID != identityDigest(Owner{OldID: 1}, samples[i+1]) {
			t.Fatal("change identity", i)
		}
	}
	if _, err = p.ExecContext(ctx, "UPDATE health_change SET payload_cipher='invalid' WHERE revision=?", changes[0].Revision); err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, err = LoadStatisticsSamples(ctx, p, 1, query, box, false); err == nil {
		t.Fatal("corrupt current history accepted")
	}
	if _, err = StatisticsChanges(ctx, p, 1, after, through, box); err == nil {
		t.Fatal("corrupt change accepted")
	}
}

var statisticsDecodedSink []Sample

func BenchmarkStatisticsAuthenticatedDecode(b *testing.B) {
	owner, sample := sampleBenchmarkInput()
	owner.OldID = 1
	box, err := securestore.New(base64.StdEncoding.EncodeToString(make([]byte, 32)))
	if err != nil {
		b.Fatal(err)
	}
	var records [128]ProjectionPayload
	var ids [128]string
	for i := range records {
		sample.RecordID = strconv.Itoa(i)
		sample.Metadata = map[string]string{"sensor": strconv.Itoa(i)}
		id := identityDigest(owner, sample)
		ids[i] = id
		raw, err := json.Marshal(Record{SampleID: id, OldID: 1, Revision: int64(i + 1), Sample: sample})
		if err != nil {
			b.Fatal(err)
		}
		cipher, err := box.SealBytes(raw, changePayloadScope(int64(i+1), 1, id))
		if err != nil {
			b.Fatal(err)
		}
		ref := sampleHistoryReference + cipher
		records[i] = ProjectionPayload{Cipher: &ref}
	}
	for _, reuse := range []bool{false, true} {
		name := "owned"
		if reuse {
			name = "reuse"
		}
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				var buf []byte
				var scratch *[]byte
				if reuse {
					scratch = &buf
				}
				out := make([]Sample, len(records))
				for i, p := range records {
					raw, err := p.openSample(box, ids[i], 1, int64(i+1), scratch)
					if err != nil {
						b.Fatal(err)
					}
					if err = fastjson.Unmarshal(raw, &out[i]); err != nil {
						b.Fatal(err)
					}
				}
				if out[0].RecordID != "0" || out[127].RecordID != "127" {
					b.Fatal("ownership")
				}
				statisticsDecodedSink = out
			}
		})
	}
}
