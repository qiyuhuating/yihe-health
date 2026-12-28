package health

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"time"

	fastjson "github.com/goccy/go-json"

	"yihe-care/internal/db"
	"yihe-care/internal/securestore"
)

type StatisticsQuery struct {
	Source       string
	SourceDevice string
	Metric       string
	Semantics    string
	From         time.Time
	To           time.Time
}

// StatisticsRevision reads the resident-scoped committed statistics clock.
func StatisticsRevision(ctx context.Context, store db.RowQuerier, residentID int64) (int64, error) {
	var revision int64
	err := store.QueryRowContext(ctx,
		"SELECT COALESCE((SELECT revision FROM health_owner_clock WHERE old_id=?),0)",
		residentID).Scan(&revision)
	return revision, err
}

// LoadStatisticsSamples returns only samples inside the requested window,
// retaining exact-byte matching under MySQL's trailing-space-insensitive collations.
func LoadStatisticsSamples(ctx context.Context, store db.RowsQuerier, residentID int64, query StatisticsQuery, box *securestore.Box, collectIDs bool) ([]Sample, []string, int, bool, error) {
	sourceFilter, filterArgs := exactSeriesFilter(ctx, Sample{Source: query.Source, SourceDevice: query.SourceDevice, Metric: query.Metric, Semantics: query.Semantics})
	upper := query.To.UnixMicro()
	if query.To.Nanosecond()%1000 != 0 {
		upper++
	}
	samples := []Sample{}
	var ids []string
	candidates := 0
	projectionEligible := true
	var scratch []byte
	err := db.QueryEach(ctx, store, func(rows *sql.Rows) error {
		candidates++
		var key, raw sql.RawBytes
		var revision, indexedStart int64
		var cipher sql.NullString
		var sample Sample
		if err := rows.Scan(&key, &revision, &raw, &cipher, &indexedStart); err != nil {
			return err
		}
		if len(key) != 32 {
			return errors.New("invalid statistics sample identity width")
		}
		var id string
		if cipher.Valid || collectIDs {
			id = hex.EncodeToString(key)
		}
		stored := ProjectionPayload{JSON: raw}
		if cipher.Valid {
			stored.Cipher = &cipher.String
		}
		payload, err := stored.openSample(box, id, residentID, revision, &scratch)
		if err != nil {
			return err
		}
		if err := fastjson.Unmarshal(payload, &sample); err != nil {
			return err
		}
		if sample.Start.UnixMicro() != indexedStart {
			projectionEligible = false
		}
		if sample.InWindow(query.From, query.To) {
			samples = append(samples, sample)
			if collectIDs {
				ids = append(ids, id)
			}
		}
		return nil
	}, `SELECT sample_id,revision,payload,`+SampleCipherSQL+`,sample_start FROM health_sample
		 WHERE old_id=? AND `+sourceFilter+` AND NOT deleted
		 AND sample_start<?
		 AND (sample_start>=? OR (?='interval' AND sample_end>=?))
		 ORDER BY revision LIMIT 10001`,
		append(append([]any{residentID}, filterArgs...), upper, query.From.UnixMicro(), query.Semantics, query.From.UnixMicro())...)
	if err != nil {
		return nil, nil, 0, false, err
	}
	return samples, ids, candidates, projectionEligible, nil
}
