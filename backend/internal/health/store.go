package health

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"unicode/utf8"

	"yihe-care/internal/observability"
	"yihe-care/internal/securestore"
)

var ErrConflict = errors.New("same source record version has different content")
var ErrSourceDeviceMismatch = errors.New("sample source device does not match authenticated device")

type Owner struct {
	OldID    int64
	DeviceID *int64
	Epoch    int64
}
type Record struct {
	SampleID string `json:"sampleId"`
	OldID    int64  `json:"oldId"`
	DeviceID *int64 `json:"deviceId"`
	Epoch    int64  `json:"bindingVersion"`
	Revision int64  `json:"revision"`
	Sample   Sample `json:"sample"`
}

func Digest(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

// Save participates in the caller's transaction; ownership is part of identity.
func Save(ctx context.Context, tx *sql.Tx, o Owner, s Sample) (int64, bool, error) {
	revision, duplicates, err := SaveBatch(ctx, tx, o, []Sample{s})
	return revision, duplicates == 1, err
}

// SaveBatch preserves the ordered version history of every input while writing
// final samples and their change events in two SQL statements. The revision
// owner clock remains locked through commit, preserving each owner's cursor
// ordering. MySQL reserves globally unique revision ranges infrequently.
func SaveBatch(ctx context.Context, tx *sql.Tx, o Owner, samples []Sample) (int64, int, error) {
	batch, err := PrepareBatch(samples)
	if err != nil {
		return 0, 0, err
	}
	return batch.Save(ctx, tx, o)
}

// PreparedBatch holds validated, encoded samples without an owner or revision.
// It belongs to one request and must not be saved concurrently.
type PreparedBatch struct {
	input                               []preparedSample
	minimumVersion                      int64
	payloadBytes                        int // sum of immutable canonical payload lengths
	requireAllNew                       bool
	projectionBefore, projectionThrough int64
	prepared                            ownerPreparation
}

// PrepareBatch performs owner-independent work before acquiring database locks.
func PrepareBatch(samples []Sample) (PreparedBatch, error) {
	return prepareBatch(samples, nil)
}

// PrepareDeviceBatch checks each source before normalizing that sample, retaining
// upload validation order without a second pass over the input.
func PrepareDeviceBatch(device string, samples []Sample) (PreparedBatch, error) {
	return prepareBatch(samples, &device)
}

func prepareBatch(samples []Sample, device *string) (PreparedBatch, error) {
	if len(samples) < 1 || len(samples) > 200 {
		return PreparedBatch{}, fmt.Errorf("batch must contain 1..200 samples")
	}
	input := make([]preparedSample, 0, len(samples))
	values := make([]float64, len(samples))
	minimumVersion := samples[0].Version
	payloadBytes := 0
	// Modest chunks reduce repeated growth for ordinary records. An oversized
	// allocation is not retained for subsequent records.
	var arena []byte
	if len(samples) > 1 {
		arena = make([]byte, 0, min(len(samples)*256, 32768))
	}
	for i, s := range samples {
		if device != nil && s.SourceDevice != *device {
			return PreparedBatch{}, ErrSourceDeviceMismatch
		}
		s, err := s.normalizeInto(&values[i])
		if err != nil {
			return PreparedBatch{}, err
		}
		minimumVersion = min(minimumVersion, s.Version)
		var b []byte
		if len(samples) == 1 {
			b, err = marshalSampleFast(s)
		} else {
			start := len(arena)
			// Reserve a modest chunk when the preceding one is nearly full.
			if cap(arena)-start < 256 {
				arena = make([]byte, 0, min((len(samples)-i)*256, 32768))
				start = 0
			}
			encoded, encodeErr := appendSampleFast(arena, s)
			err = encodeErr
			if err == nil {
				b = encoded[start:len(encoded):len(encoded)]
				// Retain only moderate chunks for subsequent records.
				if cap(encoded) <= 65536 {
					arena = encoded
				} else {
					arena = nil
				}
			}
		}
		if err != nil {
			return PreparedBatch{}, err
		}
		// Each nonnil value owns a distinct batch-local scalar. Retain it
		// for committed projections, but never retain caller metadata.
		s.Metadata = nil
		input = append(input, preparedSample{payload: b, sample: s})
		payloadBytes += len(b)
	}
	return PreparedBatch{input: input, minimumVersion: minimumVersion, payloadBytes: payloadBytes}, nil
}

// ownerPreparation is a one-shot, nonauthoritative identity plan. It does not
// reserve revisions or authorize a write. Compare owner fields by value, not
// pointer identity, before consuming the plan inside the transaction.
type ownerPreparation struct {
	oldID, deviceID, epoch int64
	hasDevice              bool
	ids                    []any
	seen                   map[[32]byte]uint8
}

func (p *ownerPreparation) matches(o Owner) bool {
	return p.ids != nil && p.oldID == o.OldID && p.epoch == o.Epoch &&
		p.hasDevice == (o.DeviceID != nil) && (!p.hasDevice || p.deviceID == *o.DeviceID)
}

// PrepareOwner moves hashing and lookup argument construction outside BEGIN.
// SaveProtected must still receive the authoritative, revalidated owner.
func (batch *PreparedBatch) PrepareOwner(o Owner) {
	p := ownerPreparation{oldID: o.OldID, epoch: o.Epoch,
		ids: make([]any, 1, len(batch.input)+1), seen: make(map[[32]byte]uint8, len(batch.input))}
	if o.DeviceID != nil {
		p.hasDevice, p.deviceID = true, *o.DeviceID
	}
	assignBatchIdentities(o, batch.input)
	for i := range batch.input {
		item := &batch.input[i]
		if _, exists := p.seen[item.key]; !exists {
			p.ids = append(p.ids, item.key[:])
			p.seen[item.key] = uint8(i + 1)
		}
	}
	batch.prepared = p
}

// Save derives identity from the caller's locked owner and preserves the same
// version/conflict/history transaction as SaveBatch.
func (batch *PreparedBatch) Save(ctx context.Context, tx *sql.Tx, o Owner) (int64, int, error) {
	return batch.SaveProtected(ctx, tx, o, nil)
}

// SaveProtected also seals samples, change events and latest-series payloads when
// the service data key is configured.
func (batch *PreparedBatch) SaveProtected(ctx context.Context, tx *sql.Tx, o Owner, box *securestore.Box) (int64, int, error) {
	return batch.saveProtected(ctx, tx, o, box, nil)
}

// SaveProtectedGroup evaluates all versions under the owner lock before
// reserving revisions or modifying samples. Admission must either atomically
// reserve the group nonces and return true, or return false without any DML
// effects. Any nonsemantic error requires the caller to roll back the tx.
func (batch *PreparedBatch) SaveProtectedGroup(ctx context.Context, tx *sql.Tx, o Owner, box *securestore.Box, admit func() (bool, error)) (int64, int, error) {
	if batch == nil || !batch.requireAllNew || admit == nil {
		return 0, 0, errors.New("invalid grouped write")
	}
	return batch.saveProtected(ctx, tx, o, box, admit)
}
func (batch *PreparedBatch) saveProtected(ctx context.Context, tx *sql.Tx, o Owner, box *securestore.Box, admit func() (bool, error)) (int64, int, error) {
	if batch == nil || len(batch.input) < 1 || len(batch.input) > 200 {
		return 0, 0, fmt.Errorf("batch must contain 1..200 samples")
	}
	batch.projectionBefore, batch.projectionThrough = 0, 0
	input := batch.input
	if !batch.prepared.matches(o) {
		batch.PrepareOwner(o)
	}
	ids, seen := batch.prepared.ids, batch.prepared.seen
	// Even a rolled-back save consumes its request-local identity plan.
	batch.prepared = ownerPreparation{}
	trace := observability.TransactionTraceFrom(ctx)
	started := trace.Start()
	clock, err := lockOwner(ctx, tx, o.OldID)
	trace.End("health_owner_lock", started)
	if err != nil {
		return 0, 0, err
	}
	started = trace.Start()
	previous, storedCount, err := loadStoredSamples(ctx, tx, ids, input, seen, batch.minimumVersion, o.OldID, box)
	trace.End("health_sample_lookup", started)
	if err != nil {
		return 0, 0, err
	}
	existingOnly := existingUpdateEnabled(ctx) && storedCount == len(ids)-1
	started = trace.Start()
	selection, err := selectBatch(input, previous, seen)
	trace.End("health_selection", started)
	if err != nil {
		return 0, 0, err
	}
	if batch.requireAllNew && selection.duplicates != 0 {
		return 0, 0, ErrGroupDuplicate
	}
	if admit != nil {
		accepted, err := admit()
		if err != nil {
			return 0, 0, err
		}
		if !accepted {
			return 0, 0, ErrGroupDeclined
		}
	}
	if len(selection.events) == 0 {
		return selection.cursor, selection.duplicates, nil
	}
	started = trace.Start()
	revision, err := clock.allocate(ctx, tx, len(selection.events))
	trace.End("health_revision_reserve", started)
	if err != nil {
		return 0, 0, err
	}
	for _, index := range selection.events {
		revision++
		input[index].revision = revision
	}
	cursor := max(selection.cursor, revision)
	scratch := borrowBatchArgs(max(len(selection.final)*15, len(selection.events)*5))
	defer releaseBatchArgs(scratch)
	args := scratch.values[:0]
	ownerID, epoch := any(o.OldID), any(o.Epoch)
	var reference any
	if box != nil {
		reference = sampleHistoryReference
	}
	var nullJSON any = json.RawMessage(nil)
	type seriesArgs struct{ source, device, metric, semantics string }
	var previousSeries seriesArgs
	var sourceArg, deviceArg, metricArg, semanticsArg any
	first := true
	for _, index := range pageLocalityOrder(ctx, input, selection.final) {
		item := &input[index]
		s := &item.sample
		series := seriesArgs{s.Source, s.SourceDevice, s.Metric, s.Semantics}
		if first || series != previousSeries {
			sourceArg, deviceArg, metricArg, semanticsArg = s.Source, s.SourceDevice, s.Metric, s.Semantics
			previousSeries, first = series, false
		}
		if existingOnly {
			var payload any
			if box == nil && item.payload != nil {
				payload = string(item.payload)
			}
			args = append(args, item.id, s.Version, item.revision, payload, reference, sourceArg, deviceArg, metricArg, semanticsArg, s.Start.UnixMicro(), s.End.UnixMicro(), s.Deleted)
		} else {
			payload := nullJSON
			if box == nil {
				payload = json.RawMessage(item.payload)
			}
			args = append(args, item.key[:], ownerID, o.DeviceID, epoch, s.Version, item.revision, payload, reference, sourceArg, deviceArg, metricArg, semanticsArg, s.Start.UnixMicro(), s.End.UnixMicro(), s.Deleted)
		}
	}
	started = trace.Start()
	if existingOnly {
		err = executeExistingUpdate(ctx, tx, args, len(selection.final))
		trace.End("health_current_update", started)
	} else {
		_, err = tx.ExecContext(ctx, batchSQL(batchUpsert, len(selection.final)), args...)
		trace.End("health_current_upsert", started)
	}
	if err != nil {
		return 0, 0, err
	}
	// Exec consumes arguments synchronously; reuse the transaction-private backing
	// array for history instead of allocating another large pointer slice.
	args = args[:0]
	started = trace.Start()
	args, history, err := appendChangeRows(args, o, input, selection.events, box, compactHistoryEncoding(ctx))
	trace.End("health_history_encode", started)
	defer releaseHistoryBuffer(history)
	if err != nil {
		return 0, 0, err
	}
	started = trace.Start()
	_, err = tx.ExecContext(ctx, batchSQL(batchChanges, len(selection.events)), args...)
	trace.End("health_history_insert", started)
	if err != nil {
		return 0, 0, fmt.Errorf("save health change: %w", err)
	}
	started = trace.Start()
	err = refreshLatest(ctx, tx, o, input, selection.final, box)
	trace.End("health_latest_refresh", started)
	if err != nil {
		return 0, 0, err
	}
	// Daily projections are versioned by the committed owner clock.
	// Invalidation is implicit: no daily row is locked or rewritten here.
	started = trace.Start()
	err = clock.publish(ctx, tx, o.OldID, revision)
	trace.End("health_revision_refill", started)
	if err != nil {
		return 0, 0, err
	}
	batch.projectionBefore, batch.projectionThrough = clock.revision, revision
	return cursor, selection.duplicates, nil
}

// StatisticsProjectionRange identifies the exact owner-clock transition
// prepared by SaveProtected. Publish it only after the caller's commit succeeds.
func (batch *PreparedBatch) StatisticsProjectionRange() (int64, int64) {
	return batch.projectionBefore, batch.projectionThrough
}

// StatisticsProjectionSources visits the prepared batch's source identities.
// Include duplicate-only series so their committed owner revision can advance.
// The iterator exposes no mutable samples or caller-owned metadata.
func (batch *PreparedBatch) StatisticsProjectionSources(yield func(source, device string) bool) {
	for i := range batch.input {
		s := &batch.input[i].sample
		if !yield(s.Source, s.SourceDevice) {
			return
		}
	}
}

// StatisticsProjectionChanges returns a read-only view of the accepted
// revisions, in event order. The normalized batch owns the measurement;
// metadata is not needed by the statistics projection. Use the canonical
// encoding when a source string or timestamp may change during JSON encoding.
func (batch *PreparedBatch) StatisticsProjectionChanges(o Owner) ([]Record, error) {
	if batch.projectionThrough == 0 {
		return nil, nil
	}
	records := make([]Record, 0, len(batch.input))
	for i := range batch.input {
		item := &batch.input[i]
		if item.revision == 0 {
			continue
		}
		records = append(records, Record{
			SampleID: item.id, OldID: o.OldID, DeviceID: o.DeviceID,
			Epoch: o.Epoch, Revision: item.revision, Sample: item.sample,
		})
		sample := &records[len(records)-1].Sample
		if !utf8.ValidString(sample.Source) || !utf8.ValidString(sample.SourceDevice) ||
			!safeSampleTime(sample.Start) || !safeSampleTime(sample.End) {
			*sample = Sample{}
			if err := json.Unmarshal(item.payload, sample); err != nil {
				return nil, err
			}
		}
	}
	return records, nil
}

// Each history event views its own span in one transaction-private buffer.
// Exec consumes these bytes before the argument buffer is reused.
func appendChangeRows(args []any, o Owner, input []preparedSample, events []uint8, box *securestore.Box, mode historyEncoding) ([]any, *historyBuffer, error) {
	if mode == historyPackedSlab && box != nil {
		return appendPackedSlabRows(args, o, input, events, box)
	}
	if mode == historyPacked && box != nil {
		var scratch []byte
		ownerID := any(o.OldID)
		for _, index := range events {
			event := &input[index]
			scratch = packHistory(scratch[:0], o, event.payload)
			cipher, err := box.SealCompactBytes(scratch, changePayloadScope(event.revision, o.OldID, event.id))
			if err != nil || len(cipher) > maxProjectionCipherBytes {
				return nil, nil, errors.New("cannot seal packed health history")
			}
			args = append(args, event.revision, ownerID, event.key[:], json.RawMessage(nil), cipher)
		}
		return args, nil, nil
	}
	var header [128]byte
	ownerTail := append(header[:0], `","oldId":`...)
	ownerTail = strconv.AppendInt(ownerTail, o.OldID, 10)
	ownerTail = append(ownerTail, `,"deviceId":`...)
	if o.DeviceID == nil {
		ownerTail = append(ownerTail, "null"...)
	} else {
		ownerTail = strconv.AppendInt(ownerTail, *o.DeviceID, 10)
	}
	ownerTail = append(ownerTail, `,"bindingVersion":`...)
	ownerTail = strconv.AppendInt(ownerTail, o.Epoch, 10)
	ownerTail = append(ownerTail, `,"revision":`...)
	capacity := 0
	for _, index := range events {
		event := &input[index]
		capacity += len(event.payload) + len(event.id) + len(ownerTail) + len(`{"sampleId":"`) + 20 + len(`,"sample":`) + 1
	}
	if mode == historyText && box != nil && len(events) >= 4 {
		// Bound the pooled ciphertext slab. Larger batches keep the original
		// independently owned envelope path.
		total, largest := 0, 0
		for _, index := range events {
			event := &input[index]
			size := len(event.payload) + len(event.id) + len(ownerTail) + len(`{"sampleId":"`) + 20 + len(`,"sample":`) + 1
			if size > maxProjectionCipherBytes {
				total = 0
				break
			}
			total += box.EncodedSize(size)
			largest = max(largest, size)
			if total > historyLimits[len(historyLimits)-1] {
				total = 0
				break
			}
		}
		if total > 0 {
			return appendTextHistoryRows(args, o, input, events, box, ownerTail, total, largest)
		}
	}
	history := borrowHistoryBuffer(capacity)
	var payloads []byte
	if history == nil {
		payloads = make([]byte, 0, capacity)
	} else {
		payloads = history.bytes[:0]
	}
	ownerID := any(o.OldID)
	for _, index := range events {
		event := &input[index]
		start := len(payloads)
		payloads = append(payloads, `{"sampleId":"`...)
		// IDs are SHA-256 hex; the sample already owns its JSON snapshot.
		payloads = append(payloads, event.id...)
		payloads = append(payloads, ownerTail...)
		payloads = strconv.AppendInt(payloads, event.revision, 10)
		payloads = append(payloads, `,"sample":`...)
		payloads = append(payloads, event.payload...)
		payloads = append(payloads, '}')
		raw := json.RawMessage(payloads[start:len(payloads):len(payloads)])
		scope := changePayloadScope(event.revision, o.OldID, event.id)
		if mode == historyBinary && box != nil {
			cipher, err := box.SealCompactBytes(raw, scope)
			if err != nil || len(cipher) > maxProjectionCipherBytes {
				return nil, history, errors.New("cannot seal compact health history payload")
			}
			args = append(args, event.revision, ownerID, event.key[:], json.RawMessage(nil), cipher)
			continue
		}
		stored, err := protectProjection(box, raw, scope)
		if err != nil {
			return nil, history, err
		}
		args = append(args, event.revision, ownerID, event.key[:], stored.jsonArgument(), stored.Cipher)
	}
	return args, history, nil
}

func loadStoredSamples(ctx context.Context, tx *sql.Tx, ids []any, input []preparedSample, slots map[[32]byte]uint8, minimumVersion, owner int64, box *securestore.Box) ([]storedSample, int, error) {
	// Older stored versions cannot require equality/conflict comparison against
	// any input in this batch. Keep their metadata but avoid serializing and
	// transferring the JSON under the owner lock. Equal/newer versions retain
	// payloads, including mixed-version and out-of-order batches.
	ids[0] = minimumVersion
	rows, err := tx.QueryContext(ctx, batchSQL(batchLookup, len(ids)-1), ids...)
	if err != nil {
		return nil, 0, err
	}
	previous := make([]storedSample, len(input))
	count := 0
	var key sql.RawBytes
	var version, revision int64
	var raw sql.RawBytes
	var cipher sql.NullString
	var scratch []byte
	for rows.Next() {
		if err = rows.Scan(&key, &version, &revision, &raw, &cipher); err != nil {
			break
		}
		if len(key) != 32 {
			err = errors.New("invalid stored sample identity width")
			break
		}
		slot := slots[[32]byte(key)]
		if slot == 0 || previous[slot-1].exists {
			err = errors.New("unexpected stored sample identity")
			break
		}
		id := input[slot-1].id
		item := storedSample{version: version, revision: revision, exists: true}
		stored := ProjectionPayload{JSON: raw}
		if cipher.Valid {
			stored.Cipher = &cipher.String
		}
		if version >= minimumVersion {
			item.payload, err = stored.OpenSample(box, id, owner, revision)
			if !cipher.Valid {
				// RawBytes expires on the next scan; conflict checks need an
				// owned copy only for versions that can actually be compared.
				item.payload = bytes.Clone(item.payload)
			}
		} else if cipher.Valid {
			// Authenticate obsolete ciphertext without retaining plaintext.
			// Missing keys and corrupt values must still abort the batch.
			_, err = stored.openSample(box, id, owner, revision, &scratch)
		}
		if err != nil {
			break
		}
		previous[slot-1] = item
		count++
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	if err != nil {
		return nil, 0, err
	}
	return previous, count, nil
}
