package health

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"yihe-care/internal/securestore"
)

type latestReferenceKey struct{}

func WithExperimentalLatestReference(ctx context.Context) context.Context {
	return context.WithValue(ctx, latestReferenceKey{}, true)
}
func latestReferenceEnabled(ctx context.Context) bool {
	enabled, _ := ctx.Value(latestReferenceKey{}).(bool)
	return enabled
}

// Use the same immutable revision as the sample reference, but verify all
// latest routing fields against the authenticated record before returning it.
const latestResolvedCipherSQL = "CASE WHEN CAST(l.payload_cipher AS BINARY)=0x01 THEN CONCAT(0x01,COALESCE((SELECT hc.payload_cipher FROM health_change hc WHERE hc.revision=l.revision AND hc.old_id=l.old_id AND hc.sample_id=l.sample_id),_binary'')) WHEN LEFT(CAST(l.payload_cipher AS BINARY),1)=0x01 THEN _binary'' ELSE l.payload_cipher END"

func latestIsReference(p ProjectionPayload) bool {
	return p.Cipher != nil && len(*p.Cipher) > 0 && (*p.Cipher)[0] == sampleHistoryReference[0]
}

func openLatestPayload(p ProjectionPayload, box *securestore.Box, rec Record, series []byte) (json.RawMessage, error) {
	if !latestIsReference(p) {
		return p.Open(box, latestPayloadScope(rec.OldID, series, rec.Revision))
	}
	if p.JSON != nil || len(*p.Cipher) < 2 {
		return nil, errors.New("missing latest history")
	}
	cipher := (*p.Cipher)[1:]
	raw, err := (ProjectionPayload{Cipher: &cipher}).Open(box, changePayloadScope(rec.Revision, rec.OldID, rec.SampleID))
	if err != nil {
		return nil, err
	}
	var event struct {
		SampleID        string
		OldID, Revision int64
		DeviceID        *int64
		Epoch           int64 `json:"bindingVersion"`
		Sample          json.RawMessage
	}
	if err = json.Unmarshal(raw, &event); err != nil {
		return nil, err
	}
	sameDevice := rec.DeviceID == nil && event.DeviceID == nil || rec.DeviceID != nil && event.DeviceID != nil && *rec.DeviceID == *event.DeviceID
	var sample Sample
	if err = json.Unmarshal(event.Sample, &sample); err != nil {
		return nil, err
	}
	key := latestKey(sample)
	if !sameDevice || event.SampleID != rec.SampleID || event.OldID != rec.OldID || event.Revision != rec.Revision || event.Epoch != rec.Epoch || string(key[:]) != string(series) || sample.Deleted {
		return nil, errors.New("latest history identity mismatch")
	}
	return event.Sample, nil
}

func latestReferencePayload() ProjectionPayload {
	ref := sampleHistoryReference
	return ProjectionPayload{Cipher: &ref}
}

// Cold reconstruction and backward corrections can select imported rows
// without a protected history. Only replace a verified matching ciphertext.
func protectLatestRecord(ctx context.Context, tx *sql.Tx, rec Record, series []byte, payload []byte, box *securestore.Box) (ProjectionPayload, error) {
	if latestReferenceEnabled(ctx) && box != nil {
		matched, err := matchLatestHistory(ctx, tx, rec, series, payload, box)
		if err != nil {
			return ProjectionPayload{}, err
		}
		if matched {
			return latestReferencePayload(), nil
		}
	}
	return protectProjection(box, payload, latestPayloadScope(rec.OldID, series, rec.Revision))
}

func matchLatestHistory(ctx context.Context, tx *sql.Tx, rec Record, series []byte, payload []byte, box *securestore.Box) (bool, error) {
	var cipher sql.NullString
	err := tx.QueryRowContext(ctx, "SELECT payload_cipher FROM health_change WHERE revision=? AND old_id=? AND sample_id=UNHEX(?)", rec.Revision, rec.OldID, rec.SampleID).Scan(&cipher)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	if !cipher.Valid {
		return false, nil
	}
	ref := sampleHistoryReference + cipher.String
	got, err := openLatestPayload(ProjectionPayload{Cipher: &ref}, box, rec, series)
	if err != nil {
		return false, err
	}
	if !sameHistorySample(got, payload) {
		return false, errors.New("latest history sample mismatch")
	}
	return true, nil
}

// Maintenance must authenticate every reference, not merely skip its marker.
func VerifyLatestReferences(ctx context.Context, db *sql.DB, box *securestore.Box) error {
	rows, err := db.QueryContext(ctx, "SELECT l.old_id,LOWER(HEX(l.sample_id)),l.device_id,l.epoch,l.revision,l.series_key,l.payload,"+latestResolvedCipherSQL+" FROM health_sample_latest l WHERE LEFT(CAST(l.payload_cipher AS BINARY),1)=0x01")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var rec Record
		var series []byte
		var p ProjectionPayload
		if err := rows.Scan(&rec.OldID, &rec.SampleID, &rec.DeviceID, &rec.Epoch, &rec.Revision, &series, &p.JSON, &p.Cipher); err != nil {
			return err
		}
		if _, err := openLatestPayload(p, box, rec, series); err != nil {
			return err
		}
	}
	return rows.Err()
}
