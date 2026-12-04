package handlers

import (
	"bytes"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"yihe-care/internal/health"
	"yihe-care/internal/response"
)

func BenchmarkStatisticsResponseDTO(b *testing.B) {
	req := healthStatisticsRequest{Source: "watch", SourceDevice: "WATCH001", Metric: "heart_rate", Semantics: "instant"}
	result := health.Statistics{Count: 128, Unit: "count/min", Min: health.Number(60), Max: health.Number(90), Mean: health.Number(72)}
	cached, err := json.Marshal(result)
	if err != nil {
		b.Fatal(err)
	}
	for _, arm := range []struct {
		name   string
		result any
	}{{"cold", result}, {"hot", json.RawMessage(cached)}} {
		b.Run(arm.name, func(b *testing.B) {
			w := httptest.NewRecorder()
			b.ReportAllocs()
			for b.Loop() {
				w.Body.Reset()
				writeStatistics(w, req, arm.result)
			}
		})
	}
}

func BenchmarkDailyResponseDTO(b *testing.B) {
	result := map[string]any{"count": 128.0, "mean": 72.0, "unit": "count/min"}
	at := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
	days := make([]string, 31)
	for i := range days {
		days[i] = at.AddDate(0, 0, i).Format("2006-01-02")
	}
	w := httptest.NewRecorder()
	b.ReportAllocs()
	for b.Loop() {
		w.Body.Reset()
		items := make([]dailyResponseItem, 0, len(days))
		for _, day := range days {
			items = append(items, dailyResponseItem{Day: day, Status: "ready", Statistics: result, Message: "", ComputedRevision: 5, UpdatedAt: at})
		}
		response.WriteStruct(w, http.StatusOK, dailyResponse{Items: items, Source: "watch", SourceDevice: "WATCH001", Metric: "heart_rate", Semantics: "instant", OffsetMinutes: 480, AlgorithmVersion: health.DailyAlgorithmVersion, ReturnCode: response.CodeOK})
	}
}

func TestStatisticsResponseDTOParity(t *testing.T) {
	req := healthStatisticsRequest{Source: "watch<&", SourceDevice: "设备", Metric: "heart_rate", Semantics: "instant"}
	for _, result := range []any{health.Statistics{}, health.Statistics{Count: 1, Mean: health.Number(72)}, json.RawMessage(`{"count":1,"unit":"<&"}`), health.Statistics{Mean: health.Number(math.Inf(1))}} {
		want, got := httptest.NewRecorder(), httptest.NewRecorder()
		response.OK(want, map[string]any{"statistics": result, "source": req.Source, "sourceDevice": req.SourceDevice, "metric": req.Metric, "semantics": req.Semantics})
		writeStatistics(got, req, result)
		if want.Code != got.Code || !bytes.Equal(want.Body.Bytes(), got.Body.Bytes()) {
			t.Fatalf("response changed: %d %s / %d %s", want.Code, want.Body.String(), got.Code, got.Body.String())
		}
	}
}
func TestDailyResponseDTOParity(t *testing.T) {
	at := time.Date(2026, 12, 4, 0, 0, 0, 123, time.FixedZone("report", 8*3600))
	items := []dailyResponseItem{
		{Day: "2026-12-01", Status: "ready", Statistics: map[string]any{"count": 1.0, "unknown": "<&"}, ComputedRevision: 5, UpdatedAt: at},
		{Day: "2026-12-02", Status: "pending", UpdatedAt: at},
		{Day: "2026-12-03", Status: "conflict", Message: "overlap", UpdatedAt: at},
	}
	legacy := make([]map[string]any, 0, len(items))
	for _, item := range items {
		legacy = append(legacy, map[string]any{"day": item.Day, "status": item.Status, "statistics": item.Statistics, "message": item.Message, "computedRevision": item.ComputedRevision, "updatedAt": item.UpdatedAt})
	}
	want, got := httptest.NewRecorder(), httptest.NewRecorder()
	response.OK(want, map[string]any{"items": legacy, "source": "watch", "sourceDevice": "设备", "metric": "heart_rate", "semantics": "instant", "offsetMinutes": 480, "algorithmVersion": health.DailyAlgorithmVersion})
	response.WriteStruct(got, http.StatusOK, dailyResponse{Items: items, Source: "watch", SourceDevice: "设备", Metric: "heart_rate", Semantics: "instant", OffsetMinutes: 480, AlgorithmVersion: health.DailyAlgorithmVersion, ReturnCode: response.CodeOK})
	if want.Code != got.Code || !bytes.Equal(want.Body.Bytes(), got.Body.Bytes()) {
		t.Fatalf("daily response changed: %s / %s", want.Body.String(), got.Body.String())
	}
}

func BenchmarkStatisticsCacheEncoding(b *testing.B) {
	req := healthStatisticsRequest{Source: "watch", SourceDevice: "WATCH001", Metric: "heart_rate", Semantics: "instant"}
	result := health.Statistics{Count: 128, Unit: "count/min", Min: health.Number(60), Max: health.Number(90), Mean: health.Number(72)}
	for _, reuse := range []bool{false, true} {
		name := "encode_twice"
		if reuse {
			name = "reuse_raw"
		}
		b.Run(name, func(b *testing.B) {
			w := httptest.NewRecorder()
			cache := newStatisticsCache(1 << 20)
			key := statisticsTestKey(1)
			now := time.Now()
			b.ReportAllocs()
			for b.Loop() {
				w.Body.Reset()
				raw, err := json.Marshal(result)
				if err != nil {
					b.Fatal(err)
				}
				cache.put(key, 1, raw, now)
				var output any = result
				if reuse {
					output = json.RawMessage(raw)
				}
				writeStatistics(w, req, output)
			}
		})
	}
}
