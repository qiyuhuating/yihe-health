package health

import "errors"

var ErrGroupDuplicate = errors.New("group requires all-new versions")
var ErrGroupDeclined = errors.New("group declined before write")

// JoinFreshBatches copies independently prepared inputs. The narrow fast path
// rejects duplicates before durable writes; callers may fall back independently.
func JoinFreshBatches(first, second *PreparedBatch) (PreparedBatch, bool) {
	n, m := len(first.input), len(second.input)
	if n == 0 || m == 0 || n+m > 128 {
		return PreparedBatch{}, false
	}
	// Only consolidate overlapping current identities, not unrelated inserts.
	type identity struct{ source, device, record, metric string }
	key := func(s Sample) identity { return identity{s.Source, s.SourceDevice, s.RecordID, s.Metric} }
	seen := make(map[identity]struct{}, n)
	for _, s := range first.input {
		seen[key(s.sample)] = struct{}{}
	}
	overlap := 0
	for _, s := range second.input {
		k := key(s.sample)
		if _, ok := seen[k]; ok {
			overlap++
			delete(seen, k)
		}
	}
	if overlap*2 < min(n, m) {
		return PreparedBatch{}, false
	}
	size := 0
	for _, b := range []*PreparedBatch{first, second} {
		for _, s := range b.input {
			size += len(s.payload)
			if size > 1<<20 {
				return PreparedBatch{}, false
			}
		}
	}
	input := make([]preparedSample, 0, n+m)
	input = append(input, first.input...)
	input = append(input, second.input...)
	for i := range input {
		input[i].revision = 0
	}
	return PreparedBatch{input: input, minimumVersion: min(first.minimumVersion, second.minimumVersion), requireAllNew: true}, true
}

// GroupWorkUnits counts canonical encoded bytes and rows, before acquiring a
// SQL connection. It is an estimate input, not a guarantee of lock duration.
func (batch *PreparedBatch) GroupWorkUnits() int {
	bytes := 0
	for _, s := range batch.input {
		bytes += len(s.payload)
	}
	return len(batch.input) + (bytes+255)/256
}
