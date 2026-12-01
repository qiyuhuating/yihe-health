package health

import (
	"encoding/json"
	"errors"

	"yihe-care/internal/securestore"
)

// The bounded batch allocates one immutable ciphertext slab. Each argument
// references its own nonoverlapping, capacity-limited segment. Oversized
// batches keep the per-envelope path rather than retaining a giant slab.
func appendPackedSlabRows(args []any, o Owner, input []preparedSample, events []uint8, box *securestore.Box) ([]any, *historyBuffer, error) {
	prefix := packHistory(nil, o, nil)
	overhead := box.CompactOverhead() + len(prefix)
	total, maxPayload := 0, 0
	for _, i := range events {
		n := len(input[i].payload)
		if n > maxProjectionCipherBytes-overhead {
			return nil, nil, errors.New("packed health history exceeds limit")
		}
		total += n + overhead
		maxPayload = max(maxPayload, n)
		if total > 4<<20 {
			return appendChangeRows(args, o, input, events, box, historyPacked)
		}
	}
	slab := make([]byte, 0, total)
	scratch := make([]byte, len(prefix), len(prefix)+maxPayload)
	copy(scratch, prefix)
	owner := any(o.OldID)
	for _, i := range events {
		event := &input[i]
		scratch = append(scratch[:len(prefix)], event.payload...)
		start := len(slab)
		var err error
		slab, err = box.AppendCompactBytes(slab, scratch, changePayloadScope(event.revision, o.OldID, event.id))
		if err != nil {
			return nil, nil, err
		}
		args = append(args, event.revision, owner, event.key[:], json.RawMessage(nil), slab[start:len(slab):len(slab)])
	}
	return args, nil, nil
}
