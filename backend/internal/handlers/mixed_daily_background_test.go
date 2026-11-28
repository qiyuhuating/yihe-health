package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"testing"

	"yihe-care/internal/db"
	"yihe-care/internal/health"
)

func seedMixedDailyBackground(t *testing.T, h *Handler) {
	t.Helper()
	for owner := int64(1); owner <= 8; owner++ {
		for _, offset := range []int{0, 60, 120, 180} {
			k := health.DailyKey{OldID: owner, Source: "synthetic", SourceDevice: fmt.Sprintf("WATCH%03d", owner), Metric: "heart_rate", Semantics: "instant", Day: "2026-10-23", OffsetMinutes: offset}
			mustExec(t, h.DB, "INSERT INTO metric_daily(cache_key,old_id,source,source_device,metric,semantics,record_day,offset_minutes) VALUES(?,?,?,?,?,?,?,?)", k.ID(), k.OldID, k.Source, k.SourceDevice, k.Metric, k.Semantics, k.Day, k.OffsetMinutes)
		}
	}
}

func runMixedDailyBackground(ctx context.Context, h *Handler, mode string) error {
	if mode == "batch" {
		if os.Getenv("MIXED_DAILY_SET_SQL") == "1" {
			ctx = health.WithExperimentalDailySetSQL(ctx)
		}
		return h.refreshDirtyDaily(ctx)
	}
	ids, err := db.QueryList(ctx, h.DB, db.ScanValue[string], "SELECT cache_key FROM metric_daily WHERE dirty=true ORDER BY updated_at,cache_key LIMIT 16")
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err = health.RefreshDaily(ctx, h.DB, id, h.Box); err != nil {
			return err
		}
	}
	return nil
}

func checkMixedDailyBackground(t *testing.T, h *Handler) {
	t.Helper()
	rows, err := h.DB.QueryContext(t.Context(), `SELECT d.cache_key,d.computed_revision,d.result,d.result_cipher,d.dirty,d.error_text,c.revision
 FROM metric_daily d JOIN health_owner_clock c ON c.old_id=d.old_id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		var id, message string
		var revision, current int64
		var dirty bool
		var stored health.ProjectionPayload
		if err = rows.Scan(&id, &revision, &stored.JSON, &stored.Cipher, &dirty, &message, &current); err != nil {
			t.Fatal(err)
		}
		if dirty || message != "" || revision <= 0 || revision > current || stored.Cipher == nil {
			t.Fatal("invalid published daily projection", id, revision, current, dirty, message)
		}
		raw, err := stored.OpenDailyResult(h.Box, id, revision)
		if err != nil {
			t.Fatal(err)
		}
		var stat health.Statistics
		if err = json.Unmarshal(raw, &stat); err != nil || stat.Count != 64 || stat.Mean == nil || *stat.Mean != 72 {
			t.Fatalf("bad mixed projection: %s count=%d mean=%v err=%v", id, stat.Count, stat.Mean, err)
		}
		count++
	}
	if err = rows.Err(); err != nil || count != 32 {
		t.Fatal("incomplete projections", count, err)
	}
}
