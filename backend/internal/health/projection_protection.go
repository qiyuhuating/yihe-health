package health

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"yihe-care/internal/securestore"
)

const maxProjectionCipherBytes = 8 << 20

type ProjectionPayload struct {
	JSON   []byte
	Cipher *string
}

func ChangePayloadScope(revision, owner, id string) string {
	return "health-change:" + revision + ":" + owner + ":" + id
}

func SamplePayloadScope(id, owner, revision string) string {
	return "health-sample:" + id + ":" + owner + ":" + revision
}

func samplePayloadScope(id string, owner, revision int64) string {
	var buf [128]byte
	b := append(buf[:0], "health-sample:"...)
	b = append(b, id...)
	b = append(b, ':')
	b = strconv.AppendInt(b, owner, 10)
	b = append(b, ':')
	b = strconv.AppendInt(b, revision, 10)
	return string(b)
}

func changePayloadScope(revision, owner int64, id string) string {
	var buf [128]byte
	return string(appendChangeScope(buf[:0], revision, owner, id))
}

func appendChangeScope(b []byte, revision, owner int64, id string) []byte {
	b = append(b, "health-change:"...)
	b = strconv.AppendInt(b, revision, 10)
	b = append(b, ':')
	b = strconv.AppendInt(b, owner, 10)
	b = append(b, ':')
	b = append(b, id...)
	return b
}

func LatestPayloadScope(owner, series, revision string) string {
	return "health-latest:" + owner + ":" + hex.EncodeToString([]byte(series)) + ":" + revision
}

func latestPayloadScope(owner int64, series []byte, revision int64) string {
	return LatestPayloadScope(strconv.FormatInt(owner, 10), string(series), strconv.FormatInt(revision, 10))
}

func DailyResultScope(id, revision string) string {
	return "health-daily:" + id + ":" + revision
}

func dailyResultScope(id string, revision int64) string {
	return DailyResultScope(id, strconv.FormatInt(revision, 10))
}

func protectProjection(box *securestore.Box, raw json.RawMessage, scope string) (ProjectionPayload, error) {
	if box == nil {
		return ProjectionPayload{JSON: raw}, nil
	}
	cipher, err := box.SealBytes(raw, scope)
	if err != nil || len(cipher) > maxProjectionCipherBytes {
		return ProjectionPayload{}, errors.New("cannot seal health projection payload")
	}
	return ProjectionPayload{Cipher: &cipher}, nil
}

// jsonArgument preserves the driver's JSON-specific text encoding, including
// SQL NULL for protected payloads. A slice conversion avoids copying plaintext.
func (p ProjectionPayload) jsonArgument() json.RawMessage {
	return json.RawMessage(p.JSON)
}

func (p ProjectionPayload) Open(box *securestore.Box, scope string) (json.RawMessage, error) {
	return p.open(box, scope, nil)
}

func (p ProjectionPayload) open(box *securestore.Box, scope string, scratch *[]byte) (json.RawMessage, error) {
	if p.Cipher == nil {
		return p.JSON, nil
	}
	if p.JSON != nil || len(*p.Cipher) > maxProjectionCipherBytes {
		return nil, errors.New("invalid protected health projection payload")
	}
	var plain []byte
	var err error
	if strings.HasPrefix(scope, "health-change:") && securestore.IsCompact(*p.Cipher) {
		plain, err = box.OpenCompactBytes(*p.Cipher, scope, scratch)
		if err == nil && len(plain) > 0 && plain[0] == packedHistoryMarker {
			plain, err = expandPackedHistory(plain, scope)
		}
	} else {
		plain, err = box.OpenBytesReuse(*p.Cipher, scope, scratch)
	}
	if err != nil || !json.Valid(plain) {
		return nil, errors.New("health projection payload authentication failed")
	}
	return json.RawMessage(plain), nil
}

func (p ProjectionPayload) OpenDailyResult(box *securestore.Box, id string, revision int64) (json.RawMessage, error) {
	return p.Open(box, dailyResultScope(id, revision))
}

func (p ProjectionPayload) OpenSample(box *securestore.Box, id string, owner, revision int64) (json.RawMessage, error) {
	return p.openSample(box, id, owner, revision, nil)
}

func (p ProjectionPayload) openSample(box *securestore.Box, id string, owner, revision int64, scratch *[]byte) (json.RawMessage, error) {
	if p.Cipher == nil {
		if p.JSON == nil {
			return nil, errors.New("health sample payload is missing")
		}
		return p.JSON, nil
	}
	if len(*p.Cipher) > 0 && (*p.Cipher)[0] == sampleHistoryReference[0] {
		return openHistorySample(p, box, id, owner, revision, scratch)
	}
	return p.open(box, samplePayloadScope(id, owner, revision), scratch)
}
