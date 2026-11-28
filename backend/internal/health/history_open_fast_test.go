package health

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"yihe-care/internal/securestore"
)

func referenceDecode(payload []byte, id string, owner, revision int64) (json.RawMessage, bool) {
	var r struct {
		SampleID        string
		OldID, Revision int64
		Sample          json.RawMessage
	}
	if json.Unmarshal(payload, &r) != nil || r.SampleID != id || r.OldID != owner || r.Revision != revision || len(r.Sample) == 0 || r.Sample[0] != '{' {
		return nil, false
	}
	return r.Sample, true
}

func historyTestRecord(id, device, epoch, sample string) []byte {
	return []byte(fmt.Sprintf(`{"sampleId":"%s","oldId":1,"deviceId":%s,"bindingVersion":%s,"revision":42,"sample":%s}`, id, device, epoch, sample))
}

func TestHistoryOpenCanonicalParity(t *testing.T) {
	id := strings.Repeat("a", 64)
	cases := [][]byte{
		historyTestRecord(id, "null", "0", `{"value":72,"text":"escaped\\\""}`),
		historyTestRecord(id, "9223372036854775807", "-9223372036854775808", `{"nested":{"a":[1,2,3]}}`),
		historyTestRecord(id, "+1", "0", `{}`),
		historyTestRecord(id, "01", "0", `{}`),
		historyTestRecord(id, "1", "0", `{"a":1},"extra":{}`),
		historyTestRecord(id, "1", "0", `{"a":1},"sample":{"a":2}`),
		historyTestRecord(id, "1", "0", `{"a":1} `),
		historyTestRecord(id, "1", "0", `null`),
		historyTestRecord(id, "1", "0", `{"a":}`),
		historyTestRecord(strings.Repeat("b", 64), "1", "0", `{}`),
		historyTestRecord(id, "1", "0", `{"a":`+strings.Repeat("[", 9999)+"0"+strings.Repeat("]", 9999)+"}"),
		[]byte(fmt.Sprintf(`{"Sample":{"x":1},"Revision":42,"OldId":1,"SampleId":"%s"}`, id)),
	}
	for i, raw := range cases {
		want, ok := referenceDecode(raw, id, 1, 42)
		got, err := checkedHistorySample(raw, id, 1, 42)
		if (err == nil) != ok || !bytes.Equal(got, want) {
			t.Fatalf("case %d parity: ok=%v err=%v", i, ok, err)
		}
	}
	canonical := historyTestRecord(id, "null", "0", `{"value":72}`)
	if got := canonicalHistorySample(canonical, id, 1, 42); !bytes.Equal(got, []byte(`{"value":72}`)) {
		t.Fatal("canonical path not used")
	}
	key := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{8}, 32))
	for _, box := range []*securestore.Box{mustHistoryBox(t, key, false), mustHistoryBox(t, key, true)} {
		cipher, err := box.SealBytes(canonical, changePayloadScope(42, 1, id))
		if err != nil {
			t.Fatal(err)
		}
		cipher = sampleHistoryReference + cipher
		p := ProjectionPayload{Cipher: &cipher}
		owned, err := p.OpenSample(box, id, 1, 42)
		if err != nil {
			t.Fatal(err)
		}
		var scratch []byte
		for range 3 {
			got, err := p.openSample(box, id, 1, 42, &scratch)
			if err != nil || !bytes.Equal(got, owned) {
				t.Fatal("scratch mismatch", err)
			}
		}
		if _, err = p.OpenSample(box, id, 1, 43); err == nil {
			t.Fatal("wrong revision authenticated")
		}
		if _, err = p.OpenSample(box, id, 2, 42); err == nil {
			t.Fatal("wrong owner authenticated")
		}
		malformed, err := box.SealBytes([]byte(`{"broken":`), changePayloadScope(42, 1, id))
		if err != nil {
			t.Fatal(err)
		}
		malformed = sampleHistoryReference + malformed
		if _, err = (ProjectionPayload{Cipher: &malformed}).OpenSample(box, id, 1, 42); err == nil {
			t.Fatal("authenticated invalid JSON accepted")
		}
	}
}
func mustHistoryBox(t testing.TB, key string, ring bool) *securestore.Box {
	t.Helper()
	var b *securestore.Box
	var err error
	if ring {
		b, err = securestore.NewKeyring("active", map[string]string{"active": key}, key)
	} else {
		b, err = securestore.New(key)
	}
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func BenchmarkHistoryOpenCanonical(b *testing.B) {
	id := strings.Repeat("a", 64)
	_, s := sampleBenchmarkInput()
	sample, err := json.Marshal(s)
	if err != nil {
		b.Fatal(err)
	}
	raw := historyTestRecord(id, "42", "7", string(sample))
	box := mustHistoryBox(b, base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{8}, 32)), true)
	scope := changePayloadScope(42, 1, id)
	cipher, err := box.SealBytes(raw, scope)
	if err != nil {
		b.Fatal(err)
	}
	ref := sampleHistoryReference + cipher
	for _, reuse := range []bool{false, true} {
		for _, mode := range []string{"old", "new"} {
			b.Run(fmt.Sprintf("%s/reuse=%v", mode, reuse), func(b *testing.B) {
				var buf []byte
				var scratch *[]byte
				if reuse {
					scratch = &buf
				}
				b.ReportAllocs()
				for b.Loop() {
					var got []byte
					if mode == "old" {
						decoded, err := box.OpenBytesReuse(cipher, ChangePayloadScope(strconv.FormatInt(42, 10), strconv.FormatInt(1, 10), id), scratch)
						if err != nil || !json.Valid(decoded) {
							b.Fatal(err)
						}
						var ok bool
						got, ok = referenceDecode(decoded, id, 1, 42)
						if !ok {
							b.Fatal("legacy decode")
						}
					} else {
						var err error
						got, err = (ProjectionPayload{Cipher: &ref}).openSample(box, id, 1, 42, scratch)
						if err != nil {
							b.Fatal(err)
						}
					}
					if !bytes.Equal(got, sample) {
						b.Fatal("sample differs")
					}
				}
			})
		}
	}
}

func TestHistoryScopeParity(t *testing.T) {
	for _, rev := range []int64{-9223372036854775808, 0, 42, 9223372036854775807} {
		for _, owner := range []int64{-1, 0, 123, 9223372036854775807} {
			for _, id := range []string{"", strings.Repeat("a", 64), strings.Repeat("x", 256)} {
				if got, want := changePayloadScope(rev, owner, id), ChangePayloadScope(strconv.FormatInt(rev, 10), strconv.FormatInt(owner, 10), id); got != want {
					t.Fatal(got, want)
				}
			}
		}
	}
}

// The optimized parser must accept exactly the same records and return
// exactly the same sample bytes as encoding/json, even with duplicate or
// reordered fields, malformed numbers and arbitrary binary input.
func FuzzHistoryOpenCanonicalParity(f *testing.F) {
	id := strings.Repeat("a", 64)
	f.Add(historyTestRecord(id, "42", "7", `{"value":72,"metadata":{"text":"\\u0026"}}`))
	f.Add(historyTestRecord(id, "null", "0", `{}`))
	f.Add(historyTestRecord(id, "1", "0", `{"a":1},"sample":{"a":2}`))
	f.Add([]byte(`{"sample":null}`))
	f.Fuzz(func(t *testing.T, payload []byte) {
		want, ok := referenceDecode(payload, id, 1, 42)
		got, err := checkedHistorySample(payload, id, 1, 42)
		if (err == nil) != ok || !bytes.Equal(got, want) {
			t.Fatal("history decoder parity")
		}
	})
}
