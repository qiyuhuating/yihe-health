package health

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"strings"

	"yihe-care/internal/jsonscan"
)

// identityDigest hashes exactly the JSON array used by the previous
// json.Marshal([]any{owner fields..., source fields...}) implementation. Normal
// device IDs contain ASCII, so appending into a stack buffer avoids interface
// boxes, reflection, and the intermediate JSON allocation. JSON encoding is
// still used for Unicode and escaped strings, preserving IDs byte-for-byte.
func identityDigest(o Owner, s Sample) string {
	hash := identityHash(o, s)
	return hex.EncodeToString(hash[:])
}

func identityHash(o Owner, s Sample) [32]byte {
	var stack [512]byte
	b := stack[:0]
	b = append(b, '[')
	b = strconv.AppendInt(b, o.OldID, 10)
	b = append(b, ',')
	if o.DeviceID == nil {
		b = append(b, "null"...)
	} else {
		b = strconv.AppendInt(b, *o.DeviceID, 10)
	}
	b = append(b, ',')
	b = strconv.AppendInt(b, o.Epoch, 10)
	b = appendJSONStringIdentity(b, s.Source)
	b = appendJSONStringIdentity(b, s.SourceDevice)
	b = appendJSONStringIdentity(b, s.RecordID)
	b = appendJSONStringIdentity(b, s.Metric)
	b = append(b, ']')
	return sha256.Sum256(b)
}

// Keep the owner and consecutive equal source fields encoded in a request-local
// buffer. Only record ID and metric must be appended again for every sample.
func assignBatchIdentities(o Owner, input []preparedSample) {
	if len(input) == 1 {
		input[0].key = identityHash(o, input[0].sample)
		input[0].id, input[0].revision = hex.EncodeToString(input[0].key[:]), 0
		return
	}
	var stack [512]byte
	var encoded [64]byte
	var ids strings.Builder
	ids.Grow(len(input) * 64)
	b := append(stack[:0], '[')
	b = strconv.AppendInt(b, o.OldID, 10)
	b = append(b, ',')
	if o.DeviceID == nil {
		b = append(b, "null"...)
	} else {
		b = strconv.AppendInt(b, *o.DeviceID, 10)
	}
	b = append(b, ',')
	b = strconv.AppendInt(b, o.Epoch, 10)
	ownerEnd := len(b)
	prefixEnd := ownerEnd
	var source, device string
	for i := range input {
		s := &input[i].sample
		if i == 0 || source != s.Source || device != s.SourceDevice {
			b = appendJSONStringIdentity(b[:ownerEnd], s.Source)
			b = appendJSONStringIdentity(b, s.SourceDevice)
			prefixEnd = len(b)
			source, device = s.Source, s.SourceDevice
		}
		b = appendJSONStringIdentity(b[:prefixEnd], s.RecordID)
		b = appendJSONStringIdentity(b, s.Metric)
		b = append(b, ']')
		hash := sha256.Sum256(b)
		hex.Encode(encoded[:], hash[:])
		input[i].key = hash
		ids.Write(encoded[:])
		input[i].revision = 0
	}
	// Immutable batch-owned hex storage: one allocation instead of one per
	// sample. Individual IDs retain only a bounded (at most 200*64) slab.
	hexIDs := ids.String()
	for i := range input {
		input[i].id = hexIDs[i*64 : (i+1)*64]
	}
}

func appendJSONStringIdentity(b []byte, value string) []byte {
	b = append(b, ',', '"')
	if jsonscan.Safe(value) {
		return append(append(b, value...), '"')
	}
	b = b[:len(b)-1]
	quoted, _ := json.Marshal(value)
	return append(b, quoted...)
}
