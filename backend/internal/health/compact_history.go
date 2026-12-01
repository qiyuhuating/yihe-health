package health

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
)

type compactHistoryKey struct{}
type historyEncoding uint8

const (
	historyText historyEncoding = iota
	historyBinary
	historyPacked
	historyPackedSlab
	historyTextRows // diagnostic baseline: original independent text envelopes
)

// Experimental selection is restricted to fixtures with a MEDIUMBLOB column.
func WithExperimentalCompactHistory(ctx context.Context) context.Context {
	return context.WithValue(ctx, compactHistoryKey{}, historyBinary)
}
func WithExperimentalPackedHistory(ctx context.Context) context.Context {
	return context.WithValue(ctx, compactHistoryKey{}, historyPacked)
}
func WithExperimentalPackedSlab(ctx context.Context) context.Context {
	return context.WithValue(ctx, compactHistoryKey{}, historyPackedSlab)
}
func compactHistoryEncoding(ctx context.Context) historyEncoding {
	mode, _ := ctx.Value(compactHistoryKey{}).(historyEncoding)
	return mode
}

// The packed plaintext marker is inside the authenticated compact envelope.
// Identity, owner and revision are already authenticated in the AAD. Retain
// only binding epoch, optional device ID and the canonical sample JSON.
const packedHistoryMarker byte = 3

func packHistory(dst []byte, owner Owner, sample []byte) []byte {
	dst = append(dst, packedHistoryMarker)
	if owner.DeviceID == nil {
		dst = append(dst, 0)
	} else {
		dst = append(dst, 1)
		dst = binary.AppendVarint(dst, *owner.DeviceID)
	}
	dst = binary.AppendVarint(dst, owner.Epoch)
	return append(dst, sample...)
}

func unpackHistory(raw []byte) (device *int64, epoch int64, sample []byte, err error) {
	invalid := errors.New("invalid packed health history")
	if len(raw) < 3 || raw[0] != packedHistoryMarker || raw[1] > 1 {
		return nil, 0, nil, invalid
	}
	flag := raw[1]
	raw = raw[2:]
	if flag == 1 {
		value, n := binary.Varint(raw)
		if n <= 0 {
			return nil, 0, nil, invalid
		}
		device = &value
		raw = raw[n:]
	}
	epoch, n := binary.Varint(raw)
	if n <= 0 {
		return nil, 0, nil, invalid
	}
	sample = raw[n:]
	if len(sample) == 0 || sample[0] != '{' || !json.Valid(sample) {
		return nil, 0, nil, invalid
	}
	return device, epoch, sample, nil
}

// Only a successful AEAD open may reach this function. Reconstitute the
// unchanged public JSON from authenticated AAD and packed plaintext.
func expandPackedHistory(raw []byte, scope string) ([]byte, error) {
	device, epoch, sample, err := unpackHistory(raw)
	if err != nil {
		return nil, err
	}
	rest, ok := strings.CutPrefix(scope, "health-change:")
	if !ok {
		return nil, errors.New("invalid history scope")
	}
	revision, rest, ok := strings.Cut(rest, ":")
	if !ok {
		return nil, errors.New("invalid history revision")
	}
	owner, id, ok := strings.Cut(rest, ":")
	if !ok || len(id) != 64 {
		return nil, errors.New("invalid history identity")
	}
	if _, err := hex.DecodeString(id); err != nil {
		return nil, err
	}
	r, err := strconv.ParseInt(revision, 10, 64)
	if err != nil {
		return nil, err
	}
	o, err := strconv.ParseInt(owner, 10, 64)
	if err != nil {
		return nil, err
	}
	// MEDIUMBLOB limits the experimental persisted payload to 16 MiB minus one.
	if len(sample) > (1<<24)-1 {
		return nil, errors.New("packed history sample exceeds MEDIUMBLOB limit")
	}
	out := make([]byte, 0, len(sample)+160)
	out = append(out, `{"sampleId":"`...)
	out = append(out, id...)
	out = append(out, `","oldId":`...)
	out = strconv.AppendInt(out, o, 10)
	out = append(out, `,"deviceId":`...)
	if device == nil {
		out = append(out, "null"...)
	} else {
		out = strconv.AppendInt(out, *device, 10)
	}
	out = append(out, `,"bindingVersion":`...)
	out = strconv.AppendInt(out, epoch, 10)
	out = append(out, `,"revision":`...)
	out = strconv.AppendInt(out, r, 10)
	out = append(out, `,"sample":`...)
	out = append(out, sample...)
	out = append(out, '}')
	return out, nil
}
