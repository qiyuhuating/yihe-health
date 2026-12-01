package health

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strconv"

	"yihe-care/internal/db"
	"yihe-care/internal/jsonscan"
	"yihe-care/internal/securestore"
)

// This binary reference is disjoint from all securestore envelopes. It denotes
// an immutable revision in health_change, not plaintext or a key identifier.
// The existing protection constraint and routing index remain intact.
// Drain old readers and writers before enabling this representation.
// Keep referenced change events immutable and retained. A downgrade requires
// restoring a matching backup or materializing every reference before use.
const sampleHistoryReference = "\x01"

const sampleResolvedTail = ".payload_cipher AS BINARY)=0x01 THEN CONCAT(0x01,COALESCE((SELECT hc.payload_cipher FROM health_change hc WHERE hc.revision="
const SampleCipherSQL = "CASE WHEN CAST(health_sample" + sampleResolvedTail + "health_sample.revision AND hc.old_id=health_sample.old_id AND hc.sample_id=health_sample.sample_id),_binary'')) WHEN LEFT(CAST(health_sample.payload_cipher AS BINARY),1)=0x01 THEN _binary'' ELSE health_sample.payload_cipher END"
const AliasedSampleCipherSQL = "CASE WHEN CAST(s" + sampleResolvedTail + "s.revision AND hc.old_id=s.old_id AND hc.sample_id=s.sample_id),_binary'')) WHEN LEFT(CAST(s.payload_cipher AS BINARY),1)=0x01 THEN _binary'' ELSE s.payload_cipher END"

// The reference is never considered an authenticated value. Missing,
// malformed and substituted history records fail closed.
func openHistorySample(p ProjectionPayload, box *securestore.Box, id string, owner, revision int64, scratch *[]byte) (json.RawMessage, error) {
	if p.JSON != nil || p.Cipher == nil || len(*p.Cipher) <= len(sampleHistoryReference) {
		return nil, errors.New("missing referenced health history payload")
	}
	cipher := (*p.Cipher)[len(sampleHistoryReference):]
	if securestore.IsCompact(cipher) && len(cipher) <= maxProjectionCipherBytes {
		raw, err := box.OpenCompactBytes(cipher, changePayloadScope(revision, owner, id), scratch)
		if err != nil {
			return nil, err
		}
		if len(raw) > 0 && raw[0] == packedHistoryMarker {
			_, _, sample, err := unpackHistory(raw)
			return sample, err
		}
		// The old compact JSON remains on the same authenticated reader path.
		// Do not decrypt it a second time.
		return checkedHistorySample(raw, id, owner, revision)
	}
	if len(cipher) > maxProjectionCipherBytes {
		return nil, errors.New("invalid protected health projection payload")
	}
	payload, err := box.OpenBytesReuse(cipher, changePayloadScope(revision, owner, id), scratch)
	if err != nil {
		return nil, errors.New("health projection payload authentication failed")
	}
	// The canonical parser validates the entire record; the general decoder
	// below validates alternative layouts. Avoid a separate JSON validity scan.
	return checkedHistorySample(payload, id, owner, revision)
}

// The canonical history writer uses one exact field order. Recognize only
// that grammar; all other layouts retain the general JSON decoder semantics.
// The returned slice aliases the authenticated plaintext. With scratch it is
// valid until the next scratch use, just like the direct sample open path.
func canonicalHistorySample(payload []byte, id string, owner, revision int64) []byte {
	if len(id) != 64 || !jsonscan.Safe(id) {
		return nil
	}
	var header [128]byte
	prefix := append(header[:0], `{"sampleId":"`...)
	prefix = append(prefix, id...)
	prefix = append(prefix, `","oldId":`...)
	prefix = strconv.AppendInt(prefix, owner, 10)
	prefix = append(prefix, `,"deviceId":`...)
	rest, ok := bytes.CutPrefix(payload, prefix)
	if !ok {
		return nil
	}
	device, rest, ok := bytes.Cut(rest, []byte(`,"bindingVersion":`))
	if !ok || (!bytes.Equal(device, []byte("null")) && !canonicalHistoryInt(device)) {
		return nil
	}
	epoch, rest, ok := bytes.Cut(rest, []byte(`,"revision":`))
	if !ok || !canonicalHistoryInt(epoch) {
		return nil
	}
	prefix = strconv.AppendInt(header[:0], revision, 10)
	prefix = append(prefix, `,"sample":`...)
	rest, ok = bytes.CutPrefix(rest, prefix)
	if !ok || len(rest) < 3 || rest[0] != '{' || rest[len(rest)-1] != '}' || rest[len(rest)-2] != '}' {
		return nil
	}
	sample := rest[: len(rest)-1 : len(rest)-1]
	// The wrapper consumes one level of encoding/json's nesting budget.
	// Large documents use the general decoder, including its depth limit.
	if len(sample) >= 10000 || !json.Valid(sample) {
		return nil
	}
	return sample
}

func canonicalHistoryInt(b []byte) bool {
	if len(b) == 0 || len(b) > 20 {
		return false
	}
	n, err := strconv.ParseInt(string(b), 10, 64)
	if err != nil {
		return false
	}
	var buf [20]byte
	return bytes.Equal(b, strconv.AppendInt(buf[:0], n, 10))
}

func checkedHistorySample(payload []byte, id string, owner, revision int64) (json.RawMessage, error) {
	if sample := canonicalHistorySample(payload, id, owner, revision); sample != nil {
		return sample, nil
	}
	var record struct {
		SampleID string
		OldID    int64
		Revision int64
		Sample   json.RawMessage
	}
	if err := json.Unmarshal(payload, &record); err != nil || record.SampleID != id || record.OldID != owner || record.Revision != revision || len(record.Sample) == 0 || record.Sample[0] != '{' {
		return nil, errors.New("referenced health history identity mismatch")
	}
	return record.Sample, nil
}

// VerifySampleReferenceIntegrity rejects a missing or mismatched historical
// reference before maintenance. The history rotation scan independently
// authenticates every referenced envelope.
func VerifySampleReferenceIntegrity(ctx context.Context, p db.RowQuerier) error {
	var broken bool
	err := p.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM health_sample s LEFT JOIN health_change c ON c.revision=s.revision AND c.old_id=s.old_id AND c.sample_id=s.sample_id WHERE LEFT(CAST(s.payload_cipher AS BINARY),1)=0x01 AND (CAST(s.payload_cipher AS BINARY)<>0x01 OR c.payload_cipher IS NULL OR c.payload IS NOT NULL))").Scan(&broken)
	if err != nil {
		return err
	}
	if broken {
		return errors.New("unresolved health sample history reference")
	}
	return nil
}
