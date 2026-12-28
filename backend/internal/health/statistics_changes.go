package health

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"

	fastjson "github.com/goccy/go-json"

	"yihe-care/internal/db"
	"yihe-care/internal/securestore"
)

const statisticsChangeLimit = 256

// StatisticsChanges reads a bounded committed owner history. Revision ranges
// are globally allocated, so gaps in the owner's revisions are legitimate.
// Every event must match its indexed identity and the final event must reach
// the caller's observed clock. Read the clock and changes in one snapshot.
func StatisticsChanges(ctx context.Context, store db.RowsQuerier, owner, after, through int64, box *securestore.Box) ([]Record, error) {
	if after <= 0 || through <= after || through > MaxRevision {
		return nil, ErrInvalidChangeRevision
	}
	var records []Record
	var scratch []byte
	err := db.QueryEach(ctx, store, func(rows *sql.Rows) error {
		var revision int64
		var key, raw sql.RawBytes
		var cipher sql.NullString
		if err := rows.Scan(&revision, &key, &raw, &cipher); err != nil {
			return err
		}
		if len(records) == statisticsChangeLimit {
			return errors.New("statistics change budget exceeded")
		}
		if len(key) != 32 {
			return errors.New("invalid statistics change identity width")
		}
		id := hex.EncodeToString(key)
		payload := []byte(raw)
		if cipher.Valid {
			stored := ProjectionPayload{JSON: raw, Cipher: &cipher.String}
			opened, err := stored.open(box, changePayloadScope(revision, owner, id), &scratch)
			if err != nil {
				return err
			}
			payload = opened
		}
		var record Record
		if err := fastjson.Unmarshal(payload, &record); err != nil {
			return err
		}
		if record.OldID != owner || record.Revision != revision || record.SampleID != id {
			return errors.New("statistics change identity mismatch")
		}
		records = append(records, record)
		return nil
	}, "SELECT revision,sample_id,payload,payload_cipher FROM health_change WHERE old_id=? AND revision>? AND revision<=? ORDER BY revision LIMIT 257",
		owner, after, through)
	if err != nil {
		return nil, err
	}
	if len(records) == 0 || records[len(records)-1].Revision != through {
		return nil, ErrInvalidChangeRevision
	}
	return records, nil
}
