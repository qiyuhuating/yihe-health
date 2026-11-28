package health

import (
	"context"
	"database/sql"
	"errors"

	"yihe-care/internal/securestore"
)

// LatestReferenceCursor is an exact clustered key, never a row offset.
// Run bounded pages with all writers, readers and rekey workers quiesced.
type LatestReferenceCursor struct {
	OldID  int64
	Series [32]byte
	Valid  bool
}
type LatestReferencePage struct {
	Next                           LatestReferenceCursor
	Verified, Rewritten, Unmatched int
}

// RewriteLatestReferencePage verifies both copies before deduplication, or
// materializes a reference back into a standalone authenticated latest value.
// Each page is atomic; an invalid envelope aborts the page without mutation.
func RewriteLatestReferencePage(ctx context.Context, db *sql.DB, box *securestore.Box, after LatestReferenceCursor, limit int, apply, materialize bool) (LatestReferencePage, error) {
	var out LatestReferencePage
	if db == nil || box == nil || limit < 1 || limit > 16 {
		return out, errors.New("invalid latest reference migration bounds")
	}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted, ReadOnly: !apply})
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	condition := "l.payload_cipher IS NOT NULL AND l.payload_cipher<>0x01"
	if materialize {
		condition = "l.payload_cipher=0x01"
	}
	query := "SELECT l.old_id,LOWER(HEX(l.sample_id)),l.device_id,l.epoch,l.revision,l.series_key,l.payload,l.payload_cipher," + latestResolvedCipherSQL + " FROM health_sample_latest l WHERE " + condition
	var args []any
	if after.Valid {
		query += " AND (l.old_id,l.series_key)>(?,?)"
		args = append(args, after.OldID, after.Series[:])
	}
	query += " ORDER BY l.old_id,l.series_key LIMIT ?"
	args = append(args, limit)
	if apply {
		query += " FOR UPDATE"
	}
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return out, err
	}
	type row struct {
		rec      Record
		series   []byte
		stored   ProjectionPayload
		original string
	}
	page := make([]row, 0, limit)
	retained := 0
	for rows.Next() {
		var r row
		if err = rows.Scan(&r.rec.OldID, &r.rec.SampleID, &r.rec.DeviceID, &r.rec.Epoch, &r.rec.Revision, &r.series, &r.stored.JSON, &r.original, &r.stored.Cipher); err != nil {
			break
		}
		if len(r.series) != 32 || r.stored.Cipher == nil || len(*r.stored.Cipher) > maxProjectionCipherBytes+1 {
			err = errors.New("invalid latest migration row")
			break
		}
		retained += len(*r.stored.Cipher) + len(r.original)
		if len(page) > 0 && retained > 16<<20 {
			break
		}
		page = append(page, r)
	}
	if err == nil {
		err = rows.Err()
	}
	closeErr := rows.Close()
	if err != nil {
		return out, err
	}
	if closeErr != nil {
		return out, closeErr
	}
	type update struct {
		row    row
		cipher string
	}
	updates := make([]update, 0, len(page))
	for _, r := range page {
		payload, err := openLatestPayload(r.stored, box, r.rec, r.series)
		if err != nil {
			return LatestReferencePage{}, err
		}
		out.Verified++
		out.Next = LatestReferenceCursor{OldID: r.rec.OldID, Series: [32]byte(r.series), Valid: true}
		var next string
		if materialize {
			next, err = box.SealBytes(payload, latestPayloadScope(r.rec.OldID, r.series, r.rec.Revision))
			if err != nil {
				return LatestReferencePage{}, err
			}
		} else {
			matched, err := matchLatestHistory(ctx, tx, r.rec, r.series, payload, box)
			if err != nil {
				return LatestReferencePage{}, err
			}
			if !matched {
				out.Unmatched++
				continue
			}
			next = sampleHistoryReference
		}
		if len(next) > maxProjectionCipherBytes {
			return LatestReferencePage{}, errors.New("latest migration ciphertext exceeds limit")
		}
		updates = append(updates, update{row: r, cipher: next})
	}
	if apply {
		for _, u := range updates {
			r := u.row
			result, err := tx.ExecContext(ctx, "UPDATE health_sample_latest SET payload_cipher=? WHERE old_id=? AND series_key=? AND revision=? AND CAST(payload_cipher AS BINARY)=CAST(? AS BINARY)", u.cipher, r.rec.OldID, r.series, r.rec.Revision, r.original)
			if err != nil {
				return LatestReferencePage{}, err
			}
			n, err := result.RowsAffected()
			if err != nil || n != 1 {
				return LatestReferencePage{}, errors.New("latest row changed during offline migration")
			}
		}
		out.Rewritten = len(updates)
	}
	if err = tx.Commit(); err != nil {
		return LatestReferencePage{}, err
	}
	return out, nil
}
