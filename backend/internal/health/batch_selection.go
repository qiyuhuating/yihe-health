package health

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// Each normalized sample has one owning slot for the lifetime of the batch.
// Selection maps/events carry indices rather than copying pointer-rich Sample
// structs. A map value larger than 128 bytes also requires a separate runtime
// allocation; byte indices avoid both that allocation and payload copying.
// These indices must never escape into a different batch or a reusable pool.
type preparedSample struct {
	id       string
	key      [32]byte
	payload  []byte
	sample   Sample
	revision int64
}

type storedSample struct {
	version, revision int64
	payload           []byte
	exists            bool
	final             uint8
}

type batchSelection struct {
	final      []uint8
	events     []uint8
	duplicates int
	cursor     int64
}

// selectBatch preserves input order and every accepted intermediate version.
// previous is transaction-private and is updated only after conflict checks.
// slots maps binary identities to one-based first input indices. The
// corresponding private prior state records the final position, if selected.
// The caller assigns revisions in events order after reserving owner clocks.
func selectBatch(input []preparedSample, previous []storedSample, slots map[[32]byte]uint8) (batchSelection, error) {
	// uint8 is intentional: a validated batch has at most 200 slots.
	// Reject a larger batch here too so future internal callers cannot wrap.
	if len(input) < 1 || len(input) > 200 {
		return batchSelection{}, fmt.Errorf("batch must contain 1..200 samples")
	}
	result := batchSelection{
		final:  make([]uint8, 0, len(slots)),
		events: make([]uint8, 0, len(input)),
	}
	for index := range input {
		item := &input[index]
		prior := &previous[slots[item.key]-1]
		if prior.exists && item.sample.Version <= prior.version {
			if item.sample.Version == prior.version && !bytes.Equal(prior.payload, item.payload) {
				var old Sample
				if err := json.Unmarshal(prior.payload, &old); err != nil {
					return batchSelection{}, err
				}
				canonical, _ := json.Marshal(old)
				if !bytes.Equal(canonical, item.payload) {
					return batchSelection{}, ErrConflict
				}
			}
			result.duplicates++
			result.cursor = max(result.cursor, prior.revision)
			continue
		}
		if prior.final == 0 {
			result.final = append(result.final, uint8(index))
			prior.final = uint8(len(result.final))
		} else {
			result.final[prior.final-1] = uint8(index)
		}
		prior.version, prior.revision, prior.payload, prior.exists = item.sample.Version, 0, item.payload, true
		result.events = append(result.events, uint8(index))
	}
	return result, nil
}
