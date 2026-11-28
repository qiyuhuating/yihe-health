package health

import (
	"encoding/json"
	"errors"
	"strconv"

	"yihe-care/internal/securestore"
)

// One bounded ciphertext slab, plus a reusable plaintext and AEAD scratch
// buffer. Only the envelope spans escape into the synchronous SQL arguments.
// The text column receives ASCII Base64 bytes, not compact binary envelopes.
func appendTextHistoryRows(args []any, o Owner, input []preparedSample, events []uint8, box *securestore.Box, ownerTail []byte, total, largest int) ([]any, *historyBuffer, error) {
	history := borrowHistoryBuffer(total)
	var ciphertext []byte
	if history == nil {
		ciphertext = make([]byte, 0, total)
	} else {
		ciphertext = history.bytes[:0]
	}
	plaintext := make([]byte, 0, largest)
	defer clear(plaintext[:cap(plaintext)])
	var scratch []byte
	var aad [160]byte
	nullJSON := any(json.RawMessage(nil))
	ownerID := any(o.OldID)
	for _, index := range events {
		event := &input[index]
		plaintext = append(plaintext[:0], `{"sampleId":"`...)
		plaintext = append(plaintext, event.id...)
		plaintext = append(plaintext, ownerTail...)
		plaintext = strconv.AppendInt(plaintext, event.revision, 10)
		plaintext = append(plaintext, `,"sample":`...)
		plaintext = append(plaintext, event.payload...)
		plaintext = append(plaintext, '}')
		start := len(ciphertext)
		var err error
		ciphertext, err = box.AppendEncodedBytesAAD(ciphertext, plaintext, appendChangeScope(aad[:0], event.revision, o.OldID, event.id), &scratch)
		if err != nil || len(ciphertext)-start > maxProjectionCipherBytes {
			return nil, history, errors.New("cannot seal health projection payload")
		}
		args = append(args, event.revision, ownerID, event.key[:], nullJSON, ciphertext[start:len(ciphertext):len(ciphertext)])
	}
	return args, history, nil
}
