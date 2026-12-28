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
	var slab []byte
	history := borrowHistoryBuffer(total)
	if history == nil {
		slab = make([]byte, 0, total)
	} else {
		slab = history.bytes[:0]
	}
	var aad [192]byte
	scratch := make([]byte, len(prefix), len(prefix)+maxPayload)
	copy(scratch, prefix)
	defer clear(scratch[:cap(scratch)])
	owner := any(o.OldID)
	for _, i := range events {
		event := &input[i]
		scratch = append(scratch[:len(prefix)], event.payload...)
		start := len(slab)
		var err error
		slab, err = box.AppendCompactBytesAAD(slab, scratch, appendChangeScope(aad[:0], event.revision, o.OldID, event.id))
		if err != nil {
			return nil, history, err
		}
		args = append(args, event.revision, owner, event.key[:], json.RawMessage(nil), slab[start:len(slab):len(slab)])
	}
	return args, history, nil
}
