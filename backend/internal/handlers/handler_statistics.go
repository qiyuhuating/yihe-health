package handlers

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"net/http"
	"time"

	"yihe-care/internal/auth"
	"yihe-care/internal/carepolicy"
	"yihe-care/internal/health"
	"yihe-care/internal/observability"
	"yihe-care/internal/response"
)

func (h *Handler) healthStatistics(w http.ResponseWriter, r *http.Request) {
	var req healthStatisticsRequest
	if !decodeHealth(w, r, &req) {
		return
	}
	if message := req.validationMessage(); message != "" {
		write400(w, message)
		return
	}
	p, ok := principalOr401(w, r)
	if !ok {
		return
	}
	oldID := req.OldID
	if oldID == 0 {
		oldID = p.OldID
	}
	// The binding is checked once, under the transaction's shared lock.
	// A separate unlocked family lookup cannot authorize the actual read.
	pool := h.DB.StatisticsPool()
	var revision int64
	var scopedRevision *int64
	if h.healthCache != nil && p.Role == auth.RoleFamily {
		scopedRevision = &revision
	}
	tx, ok := beginScopedResidentReadFor(w, r, p, pool, oldID, carepolicy.ReadHealthData, sql.LevelRepeatableRead, scopedRevision)
	if !ok {
		return
	}
	defer tx.Rollback()
	// Authorization always runs before reading the cache. The committed clock
	// detects corrections and deletes written by another server instance.
	req.OldID = oldID
	lookup := h.lookupStatisticsCache(r.Context(), tx, req, revision, scopedRevision != nil)
	if lookup.metric != "" {
		if internalError(w, tx.Commit()) {
			return
		}
		if lookup.next != nil {
			h.healthCache.core.put(lookup.next)
		}
		observability.Default.Add(lookup.metric, 1)
		writeStatistics(w, req, lookup.result)
		return
	}
	observability.Default.Add("yihe_health_statistics_db_loads_total", 1)
	samples, ids, candidates, projectionEligible, err := health.LoadStatisticsSamples(r.Context(), tx, oldID, health.StatisticsQuery{
		Source: req.Source, SourceDevice: req.SourceDevice, Metric: req.Metric,
		Semantics: req.Semantics, From: req.From, To: req.To,
	}, h.Box, lookup.eligible)
	if internalError(w, err) {
		return
	}
	if candidates > 10000 {
		response.JSON(w, 413, map[string]any{"message": "候选采样超过 10000 条，请缩短统计范围"})
		return
	}
	if internalError(w, tx.Commit()) {
		return
	}
	out, err := health.Aggregate(samples, req.From, req.To)
	if err != nil {
		conflict409(w, err.Error())
		return
	}
	var result any = out
	if lookup.cacheable {
		// The clock and samples came from the same repeatable-read view.
		// New requests still validate the current committed revision; a
		// concurrent commit cannot cause this snapshot to be mislabeled.
		if lookup.eligible && projectionEligible {
			if series := makeCoreSeries(lookup.seriesKey, lookup.revision, lookup.from, lookup.to, samples, ids, candidates, time.Now()); series != nil {
				h.healthCache.core.put(series)
			}
		}
		b, err := json.Marshal(out)
		if err == nil {
			h.healthCache.put(lookup.key, lookup.revision, b, time.Now())
			result = json.RawMessage(b)
		}
	}
	writeStatistics(w, req, result)
}

type statisticsLookup struct {
	key                 [32]byte
	revision            int64
	cacheable, eligible bool
	seriesKey           coreKey
	from, to            int64
	result              any
	metric              string
	next                *coreSeries
}

func (h *Handler) lookupStatisticsCache(ctx context.Context, tx *sql.Tx, req healthStatisticsRequest, revision int64, scoped bool) (lookup statisticsLookup) {
	cache := h.healthCache
	if cache == nil {
		return
	}
	b, err := json.Marshal(req) // Keep reporting offsets for daily totals.
	if err == nil && !scoped {
		revision, err = health.StatisticsRevision(ctx, tx, req.OldID)
	}
	if err != nil {
		observability.Default.Add("yihe_health_cache_validation_errors_total", 1)
		return
	}
	if revision <= 0 {
		return
	}
	lookup.revision, lookup.cacheable = revision, true
	lookup.key = sha256.Sum256(b)
	now := time.Now()
	if cached, hit := cache.get(lookup.key, revision, now); hit {
		lookup.result, lookup.metric = cached, "yihe_health_cache_hits_total"
		return
	}
	observability.Default.Add("yihe_health_cache_misses_total", 1)
	if cache.core == nil {
		return
	}
	lookup.seriesKey, lookup.from, lookup.to, lookup.eligible = coreWindow(req)
	if !lookup.eligible {
		return
	}
	if cached, hit := cache.core.get(lookup.seriesKey, revision, lookup.from, lookup.to, time.Now()); hit {
		lookup.result, lookup.metric = cached, "yihe_health_core_hits_total"
		return
	}
	if previous := cache.core.stale(lookup.seriesKey, revision, lookup.from, lookup.to, time.Now()); previous != nil {
		if next := h.refreshCoreProjection(ctx, tx, previous, revision); next != nil {
			if result, ok := coreQuery(next, lookup.from, lookup.to); ok {
				lookup.result, lookup.metric, lookup.next = result, "yihe_health_core_incremental_hits_total", next
			}
		}
	}
	return
}

// Field order matches the previous sorted map envelope.
type statisticsResponse struct {
	Metric       string `json:"metric"`
	ReturnCode   string `json:"returnCode"`
	Semantics    string `json:"semantics"`
	Source       string `json:"source"`
	SourceDevice string `json:"sourceDevice"`
	Statistics   any    `json:"statistics"`
}

func writeStatistics(w http.ResponseWriter, req healthStatisticsRequest, result any) {
	response.WriteStruct(w, http.StatusOK, statisticsResponse{
		Metric: req.Metric, ReturnCode: response.CodeOK, Semantics: req.Semantics,
		Source: req.Source, SourceDevice: req.SourceDevice, Statistics: result,
	})
}

// Refresh only a complete committed change range within the same read view
// as the caller's revision. The ordinary snapshot path remains available.
func (h *Handler) refreshCoreProjection(ctx context.Context, tx *sql.Tx, previous *coreSeries, revision int64) *coreSeries {
	records, err := health.StatisticsChanges(ctx, tx, previous.key.resident, previous.revision, revision, h.Box)
	if err != nil {
		return nil
	}
	return applyCoreChanges(previous, revision, records, time.Now())
}

type healthStatisticsRequest struct {
	OldID        int64     `json:"oldId"`
	Source       string    `json:"source"`
	SourceDevice string    `json:"sourceDevice"`
	Metric       string    `json:"metric"`
	Semantics    string    `json:"semantics"`
	From         time.Time `json:"from"`
	To           time.Time `json:"to"`
}

func (req healthStatisticsRequest) validationMessage() string {
	if req.Source == "" || req.SourceDevice == "" || req.Metric == "" || req.Semantics == "" || req.From.IsZero() || !req.To.After(req.From) || req.To.Sub(req.From) > 366*24*time.Hour {
		return "请明确来源、设备、指标、采样语义及不超过 366 天的时间范围"
	}
	if req.Semantics == "daily_total" {
		isMidnight := func(t time.Time) bool {
			return t.Hour() == 0 && t.Minute() == 0 && t.Second() == 0 && t.Nanosecond() == 0
		}
		_, fromOffset := req.From.Zone()
		_, toOffset := req.To.Zone()
		if !isMidnight(req.From) || !isMidnight(req.To) || fromOffset != toOffset {
			return "日累计统计须使用相同 UTC 偏移的完整自然日"
		}
	}
	return ""
}
