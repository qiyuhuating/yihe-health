package handlers

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"yihe-care/internal/auth"
	"yihe-care/internal/config"
	"yihe-care/internal/csrf"
	"yihe-care/internal/db/dbtest"
	"yihe-care/internal/health"
	"yihe-care/internal/observability"
	"yihe-care/internal/session"
)

// TestMixedSOSLatencyAB is opt-in. It uses disposable MySQL, real HTTP and
// continuously loaded, independently owned devices; SOS shares two devices
// with uploads. Report rejected uploads separately from successful latencies.
func TestMixedSOSLatencyAB(t *testing.T) {
	if os.Getenv("RUN_MIXED_SOS_AB") != "1" {
		t.Skip("opt-in mixed SOS latency A/B")
	}
	workers := 6
	if raw := os.Getenv("MIXED_SOS_WORKERS"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 2 || n > 8 {
			t.Fatal("invalid MIXED_SOS_WORKERS")
		}
		workers = n
	}
	const batchSize = 64
	const requests = 200
	authMix := os.Getenv("MIXED_SOS_AUTH") == "1"
	fixed := os.Getenv("MIXED_FIXED_ARRIVALS") == "1"
	feedback := os.Getenv("MIXED_COMMIT_FEEDBACK") == "1"
	startFeedback := os.Getenv("MIXED_START_FEEDBACK") == "1"
	if startFeedback && (!fixed || !config.Enabled("YIHE_SOS_PRIORITY") || config.Enabled("HEALTH_LATE_DEVICE_LOCK")) {
		t.Fatal("transaction-start feedback requires fixed arrivals, SOS priority, early device lock")
	}
	if feedback && !fixed {
		t.Fatal("feedback comparison requires fixed arrivals")
	}
	if fixed && !authMix {
		t.Fatal("fixed arrivals require mixed auth")
	}
	physical := mixedPhysicalEnabled(t, fixed)
	existingUpdate := os.Getenv("MIXED_EXISTING_UPDATE") == "1"
	if existingUpdate && (!fixed || !physical) {
		t.Fatal("existing update experiment requires fixed physical accounting")
	}
	burst := os.Getenv("MIXED_GROUP_BURSTS") == "1"
	if burst && (!fixed || (!physical && os.Getenv("MIXED_PS_FILE_MODE") != "1")) {
		t.Fatal("group burst requires fixed physical or isolated native trace workload")
	}
	var duplicateSamples, nonceCounter atomic.Int64
	groupBefore := healthGroupMetric("yihe_health_group_commits_total")
	fallbackBefore := healthGroupMetric("yihe_health_group_fallback_total")
	budgetBefore := healthGroupMetric("yihe_health_group_budget_denied_total")
	recheckBefore := healthGroupMetric("yihe_health_group_budget_recheck_denied_total")
	pool := dbtest.Fixture(t)
	storageArm := checkMixedStorageTuning(t, pool.DB, fixed, burst)
	compactMode := os.Getenv("MIXED_COMPACT_HISTORY")
	if compactMode != "" {
		if !fixed || (compactMode != "text" && compactMode != "binary" && compactMode != "packed" && compactMode != "slab") {
			t.Fatal("compact comparison requires fixed arrivals and text/binary/packed/slab arm")
		}
		mustExec(t, pool, "ALTER TABLE health_change MODIFY payload_cipher MEDIUMBLOB NULL")
	}
	locality := os.Getenv("MIXED_PAGE_LOCALITY")
	if locality != "" && (locality != "input" && locality != "primary" || !physical || compactMode != "slab") {
		t.Fatal("page locality requires slab physical accounting")
	}
	seriesMode := os.Getenv("MIXED_SERIES_INDEX")
	if seriesMode != "" {
		if !physical || !fixed || compactMode != "slab" || (seriesMode != "legacy" && seriesMode != "hybrid") {
			t.Fatal("series comparison requires slab and physical fixed arrivals")
		}
		if seriesMode == "hybrid" {
			mustExec(t, pool, health.ExperimentalHybridSeriesDDL())
		}
	}
	autoextend := os.Getenv("MIXED_AUTOEXTEND")
	if os.Getenv("MIXED_STORAGE_PREALLOCATE") != "" && autoextend == "" {
		t.Fatal("reserve requires extent configuration")
	}
	if autoextend != "" {
		if !fixed || !burst || compactMode != "" || (autoextend != "default" && autoextend != "large") {
			t.Fatal("extent comparison requires original fixed burst fixture")
		}
		if autoextend == "large" {
			mustExec(t, pool, "ALTER TABLE health_sample AUTOEXTEND_SIZE=8M")
			mustExec(t, pool, "ALTER TABLE health_change AUTOEXTEND_SIZE=16M")
		}
		prepareMixedStorageReserve(t, pool.DB, storageArm, autoextend, physical)
		logMixedTablespaceSizes(t, pool.DB, "before", autoextend)
	}
	seedDevice(t, pool)
	for i := 2; i <= workers; i++ {
		mustExec(t, pool, "INSERT INTO oldperson(old_id,name) VALUES(?,?)", i, fmt.Sprintf("resident-%d", i))
		mustExec(t, pool, "INSERT INTO device(device_id,device_no,secret,old_id) SELECT ?,?,secret,? FROM device WHERE device_id=1", i, fmt.Sprintf("WATCH%03d", i), i)
	}
	h := testHandler(t, pool)
	if raw := os.Getenv("MIXED_HEALTH_LIMIT"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > healthWriteConcurrency {
			t.Fatal("invalid MIXED_HEALTH_LIMIT")
		}
		h.healthWrites.limit = n
		h.healthWrites.urgentLimit = min(n, healthWriteUrgentConcurrency)
	}
	if raw := os.Getenv("MIXED_TX_LIMIT"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 || n > healthWriteConcurrency || !fixed || !physical {
			t.Fatal("invalid MIXED_TX_LIMIT")
		}
		h.healthWrites.transactionLimit.Store(int32(n))
	}
	if startFeedback {
		if os.Getenv("MIXED_TX_LIMIT") != "" || os.Getenv("MIXED_HEALTH_LIMIT") != "" {
			t.Fatal("start feedback uses matched initial budgets")
		}
		h.healthWrites.transactionLimit.Store(healthWriteConcurrency)
	}
	warmLatest := os.Getenv("MIXED_SOS_WARM_LATEST") == "1"
	latestRef := os.Getenv("MIXED_LATEST_REFERENCE") == "1"
	if latestRef && (!warmLatest || (compactMode != "packed" && compactMode != "slab")) {
		t.Fatal("latest reference experiment requires warm latest and packed history")
	}
	if warmLatest {
		for i := 1; i <= workers; i++ {
			if _, err := health.Latest(t.Context(), pool, int64(i), h.Box); err != nil {
				t.Fatal(err)
			}
		}
	}
	mux := http.NewServeMux()
	var app http.Handler = mux
	var profile *session.Session
	const phone, password = "13800000041", "MixedFixturePassword123!"
	if authMix {
		seedCareAdminDuty(t, pool, 41, "supervisor")
		hash, err := auth.Hash(password)
		if err != nil {
			t.Fatal(err)
		}
		mustExec(t, pool, "UPDATE users SET user_phone=?,password=? WHERE user_id=41", phone, hash)
		h.Sessions.UseDatabase(pool.DB, h.Box)
		profile = h.Sessions.Create(session.Principal{Role: auth.RoleAdmin, ID: 41, Phone: phone})
		if profile == nil {
			t.Fatal("fixture profile")
		}
		h.Routes(mux)
		app = AuthenticationAdmission(csrf.Middleware(h.Sessions, auth.Middleware(h.Sessions, h.EnforceAdminDuty(h.EnforceDeviceSignatures(mux)))))
	} else {
		mux.HandleFunc("/batch", h.healthBatch)
		mux.HandleFunc("/sos", h.deviceSos)
	}
	if compactMode == "binary" || compactMode == "packed" || compactMode == "slab" {
		next := app
		app = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := health.WithExperimentalCompactHistory(r.Context())
			if compactMode == "packed" {
				ctx = health.WithExperimentalPackedHistory(r.Context())
			}
			if compactMode == "slab" {
				ctx = health.WithExperimentalPackedSlab(r.Context())
			}
			if latestRef {
				ctx = health.WithExperimentalLatestReference(ctx)
			}
			if seriesMode == "hybrid" {
				ctx = health.WithExperimentalHybridSeriesIndex(ctx)
			}
			if locality == "primary" {
				ctx = health.WithExperimentalPageLocality(ctx)
			}
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
	if existingUpdate {
		next := app
		app = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(health.WithExperimentalExistingUpdate(r.Context())))
		})
	}
	var phaseMu sync.Mutex
	traceSync := os.Getenv("MIXED_TRACE_SYNC") == "1"
	if traceSync && !fixed {
		t.Fatal("sync correlation requires fixed arrivals")
	}
	type commitSpan struct {
		Lane    string `json:"lane"`
		StartNS int64  `json:"start_ns"`
		EndNS   int64  `json:"end_ns"`
	}
	var commitSpans []commitSpan
	controller := mixedCommitController{admission: &h.healthWrites, enabled: feedback, startGate: startFeedback}
	phases := make(map[string][]float64)
	if fixed || os.Getenv("MIXED_TRACE_PHASES") == "1" {
		next := app
		app = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			lane := ""
			switch r.URL.Path {
			case "/batch", "/api/v1/device/healthBatch":
				lane = "health"
			case "/sos", "/api/v1/device/sos":
				lane = "sos"
			case "/api/v1/auth/login":
				lane = "login"
			}
			if lane != "" {
				ctx := observability.WithTransactionTrace(r.Context(), func(stage string, elapsed time.Duration) {
					var end time.Time
					if traceSync && stage == "commit" {
						end = time.Now()
					}
					phaseMu.Lock()
					if !end.IsZero() {
						commitSpans = append(commitSpans, commitSpan{lane, end.Add(-elapsed).UnixNano(), end.UnixNano()})
					}
					key := lane + "." + stage
					phases[key] = append(phases[key], float64(elapsed)/float64(time.Millisecond))
					phaseMu.Unlock()
					if fixed && lane == "health" {
						controller.observe(stage, elapsed)
					}
				})
				r = r.WithContext(ctx)
			}
			next.ServeHTTP(w, r)
		})
	}
	server := httptest.NewServer(app)
	defer server.Close()
	client := &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{MaxIdleConns: 24, MaxIdleConnsPerHost: 24}}
	defer client.CloseIdleConnections()
	send := func(path string, payload any) (float64, int, error) {
		body, err := json.Marshal(payload)
		if err != nil {
			return 0, 0, err
		}
		start := time.Now()
		urlPath := path
		if authMix {
			if path == "/batch" {
				urlPath = "/api/v1/device/healthBatch"
			} else {
				urlPath = "/api/v1/device/sos"
			}
		}
		var resp *http.Response
		if burst {
			req, e := http.NewRequest("POST", server.URL+urlPath, bytes.NewReader(body))
			if e != nil {
				return 0, 0, e
			}
			device := payload.(map[string]any)["deviceNo"].(string)
			nonce := fmt.Sprintf("mixed-group-%020d", nonceCounter.Add(1))
			ts := strconv.FormatInt(time.Now().Unix(), 10)
			digest := sha256.Sum256(body)
			mac := hmac.New(sha256.New, []byte(testSecret))
			mac.Write([]byte(device + ":" + ts + ":" + nonce + ":" + hex.EncodeToString(digest[:])))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Device-Timestamp", ts)
			req.Header.Set("X-Device-Nonce", nonce)
			req.Header.Set("X-Device-Signature", hex.EncodeToString(mac.Sum(nil)))
			resp, err = client.Do(req)
		} else {
			resp, err = client.Post(server.URL+urlPath, "application/json", bytes.NewReader(body))
		}
		if err != nil {
			return 0, 0, err
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		ms := float64(time.Since(start)) / float64(time.Millisecond)
		if err != nil {
			return ms, resp.StatusCode, err
		}
		if resp.StatusCode == http.StatusServiceUnavailable {
			return ms, resp.StatusCode, nil
		}
		var out map[string]any
		if err = json.Unmarshal(data, &out); err != nil || resp.StatusCode != 200 || out["returnCode"] != "1111" {
			return ms, resp.StatusCode, fmt.Errorf("HTTP %d: %s", resp.StatusCode, data)
		}
		if path == "/batch" {
			duplicates, ok := out["duplicates"].(float64)
			if out["accepted"] != float64(batchSize) || !ok || duplicates < 0 || duplicates > batchSize || float64(int(duplicates)) != duplicates || (!burst && duplicates != 0) {
				return ms, resp.StatusCode, fmt.Errorf("invalid batch ack: %s", data)
			}
			duplicateSamples.Add(int64(duplicates))
		}
		return ms, resp.StatusCode, nil
	}
	var mu sync.Mutex
	var healthMS, sosMS, profileMS, loginMS []float64
	var rejected, profileRejected, loginRejected int
	var offered, dropped, sosOffered, sosDropped int
	var firstErr error
	fail := func(e error) {
		mu.Lock()
		if firstErr == nil {
			firstErr = e
		}
		mu.Unlock()
	}
	stop := make(chan struct{})
	var writers sync.WaitGroup
	at := time.Date(2026, 10, 23, 0, 0, 0, 0, time.UTC)
	dailyMode := os.Getenv("MIXED_DAILY_REFRESH")
	if dailyMode != "" {
		if !fixed || !physical || !burst || workers != 8 || seriesMode != "" || (dailyMode != "single" && dailyMode != "batch") {
			t.Fatal("daily background comparison requires 8-worker fixed physical burst fixture")
		}
		seedMixedDailyBackground(t, h)
	}
	configureMixedPSFileTrace(t, pool.DB)
	prepareMixedFlushPressure(t, pool.DB)
	var initialPhysical, endPhysical, initialFiles, endFiles map[string]uint64
	if physical {
		mixedPhysicalDrain(t, pool.DB, "before_traffic")
		initialPhysical = mixedPhysicalGauges(t, pool.DB)
		initialFiles = mixedTableFileBytes(t, pool.DB)
	}
	var before, after mixedDBSnapshot
	if authMix {
		before = readMixedDBSnapshot(t, pool.DB)
	}
	var binlogBefore binlogPosition
	if fixed {
		binlogBefore = readRotationBinlogPosition(t, pool.DB)
	}
	psTrace := beginMixedPSFileTrace(t, pool.DB)
	engineTrace := beginMixedEngineTrace(t, pool.DB)
	storageBefore := readStorageTuningCounters(t, pool.DB, storageArm)
	start := time.Now()
	scheduleStart := start.Add(250 * time.Millisecond)
	var dailyMS []float64
	if dailyMode != "" {
		writers.Go(func() {
			for cycle := range 2 {
				time.Sleep(time.Until(scheduleStart.Add(time.Duration(2+cycle*2) * time.Second)))
				started := time.Now()
				if err := runMixedDailyBackground(t.Context(), h, dailyMode); err != nil {
					fail(err)
					return
				}
				dailyMS = append(dailyMS, float64(time.Since(started))/float64(time.Millisecond))
			}
		})
	}
	feedbackCtx, stopFeedback := context.WithCancel(t.Context())
	defer stopFeedback()
	var feedbackWG sync.WaitGroup
	if fixed {
		feedbackWG.Go(func() { controller.run(feedbackCtx, pool.DB) })
	}
	if authMix {
		// Fixed closed-loop workload: two continuous authenticated profile
		// readers and one repeated real password/CSRF/session lifecycle.
		// The login worker paces successful cycles to stay below the
		// anonymous creation token rate. No fabricated login results.
		for range 2 {
			writers.Go(func() {
				for {
					select {
					case <-stop:
						return
					default:
					}
					ms, _, _, status, err := mixedAuthRequest(client, server.URL, "GET", "/api/v1/auth/session", profile.ID, "", nil)
					if err != nil || (status != 200 && status != 429) {
						fail(fmt.Errorf("profile status=%d: %v", status, err))
						return
					}
					mu.Lock()
					if status == 429 {
						profileRejected++
					} else {
						profileMS = append(profileMS, ms)
					}
					mu.Unlock()
				}
			})
		}
		writers.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				_, body, cookie, status, err := mixedAuthRequest(client, server.URL, "GET", "/api/v1/auth/session", "", "", nil)
				if err != nil {
					fail(err)
					return
				}
				if status == 429 {
					mu.Lock()
					loginRejected++
					mu.Unlock()
					time.Sleep(150 * time.Millisecond)
					continue
				}
				if status != 200 || cookie == "" {
					fail(fmt.Errorf("bootstrap status=%d", status))
					return
				}
				var bootstrap struct{ CSRFToken string }
				if err = json.Unmarshal(body, &bootstrap); err != nil || bootstrap.CSRFToken == "" {
					fail(fmt.Errorf("bootstrap token: %v", err))
					return
				}
				ms, body, logged, status, err := mixedAuthRequest(client, server.URL, "POST", "/api/v1/auth/login", cookie, bootstrap.CSRFToken, map[string]any{"phone": phone, "password": password})
				if err != nil {
					fail(err)
					return
				}
				if status == 429 {
					mu.Lock()
					loginRejected++
					mu.Unlock()
					time.Sleep(150 * time.Millisecond)
					continue
				}
				var result struct {
					Authenticated bool
					ReturnCode    string
				}
				if status != 200 || logged == "" || json.Unmarshal(body, &result) != nil || !result.Authenticated || result.ReturnCode != "1111" {
					fail(fmt.Errorf("login status=%d: %s", status, body))
					return
				}
				mu.Lock()
				loginMS = append(loginMS, ms)
				mu.Unlock()
				// Fetch the newly rotated token before actual logout.
				_, body, _, status, err = mixedAuthRequest(client, server.URL, "GET", "/api/v1/auth/session", logged, "", nil)
				if err != nil || status != 200 || json.Unmarshal(body, &bootstrap) != nil || bootstrap.CSRFToken == "" {
					fail(fmt.Errorf("login profile status=%d: %v", status, err))
					return
				}
				_, _, _, status, err = mixedAuthRequest(client, server.URL, "POST", "/api/v1/auth/logout", logged, bootstrap.CSRFToken, map[string]any{})
				if err != nil || status != 200 {
					fail(fmt.Errorf("logout status=%d: %v", status, err))
					return
				}
				time.Sleep(150 * time.Millisecond)
			}
		})
	}
	if fixed {
		// Fixed per-device arrival clocks, bounded queues and independent
		// producers. A slow response cannot silently reduce offered load.
		const healthPeriod = 100 * time.Millisecond
		const healthOffers = requests / 2 * 120 / 100
		for w := 1; w <= workers; w++ {
			writers.Go(func() {
				device := fmt.Sprintf("WATCH%03d", w)
				runUpload := func(v int, scheduled time.Time) {
					samples := make([]health.Sample, batchSize)
					source, sourceDevice := "synthetic", device
					if seriesMode != "" {
						source = "w"
						if w%2 == 0 {
							source = strings.Repeat("设备-α", 20)
						}
					}
					for i := range samples {
						samples[i] = health.Sample{RecordID: fmt.Sprintf("mixed-%d-%d", w, i), Source: source, SourceDevice: sourceDevice, Metric: "heart_rate", Unit: "count/min", Value: health.Number(72), Start: at, End: at, Version: int64(v)}
					}
					_, status, err := send("/batch", map[string]any{"deviceNo": device, "secret": testSecret, "bindingVersion": 1, "samples": samples})
					ms := float64(time.Since(scheduled)) / float64(time.Millisecond)
					if err != nil {
						fail(err)
						return
					}
					mu.Lock()
					defer mu.Unlock()
					if status == 503 {
						rejected++
					} else {
						healthMS = append(healthMS, ms)
					}
				}
				period, count := healthPeriod, healthOffers
				run := runUpload
				if burst {
					period, count = 3*healthPeriod, healthOffers/3
					run = func(v int, scheduled time.Time) {
						var pair sync.WaitGroup
						for i := 0; i < 3; i++ {
							version := (v-1)*3 + i + 1
							pair.Go(func() { runUpload(version, scheduled) })
							if i < 2 {
								time.Sleep(2 * time.Millisecond)
							}
						}
						pair.Wait()
					}
				}
				o, d := mixedFixedArrivals(t.Context(), scheduleStart.Add(time.Duration(w-1)*period/time.Duration(workers)), period, count, run)
				if burst {
					o *= 3
					d *= 3
				}
				mu.Lock()
				offered += o
				dropped += d
				mu.Unlock()
			})
		}
	}
	const sosPeriod = 120 * time.Millisecond
	var emergency sync.WaitGroup
	if fixed {
		for w := 1; w <= 2; w++ {
			emergency.Go(func() {
				o, d := mixedFixedArrivals(t.Context(), scheduleStart.Add(time.Duration(w-1)*sosPeriod/2), sosPeriod, requests/2, func(i int, scheduled time.Time) {
					_, status, err := send("/sos", map[string]any{"deviceNo": fmt.Sprintf("WATCH%03d", w), "secret": testSecret, "bindingVersion": 1, "requestId": fmt.Sprintf("mixed-sos-%d-%d", w, i)})
					if err != nil || status != 200 {
						fail(fmt.Errorf("SOS status=%d: %v", status, err))
						return
					}
					mu.Lock()
					sosMS = append(sosMS, float64(time.Since(scheduled))/float64(time.Millisecond))
					mu.Unlock()
				})
				mu.Lock()
				sosOffered += o
				sosDropped += d
				mu.Unlock()
			})
		}
	} else {
		for w := 1; w <= workers; w++ {
			writers.Add(1)
			go func(w int) {
				defer writers.Done()
				device := fmt.Sprintf("WATCH%03d", w)
				for v := 1; ; {
					select {
					case <-stop:
						return
					default:
					}
					samples := make([]health.Sample, batchSize)
					for i := range samples {
						samples[i] = health.Sample{RecordID: fmt.Sprintf("mixed-%d-%d", w, i), Source: "synthetic", SourceDevice: device, Metric: "heart_rate", Unit: "count/min", Value: health.Number(72), Start: at, End: at, Version: int64(v)}
					}
					ms, status, err := send("/batch", map[string]any{"deviceNo": device, "secret": testSecret, "bindingVersion": 1, "samples": samples})
					if err != nil {
						fail(err)
						return
					}
					mu.Lock()
					if status == 503 {
						rejected++
					} else {
						healthMS = append(healthMS, ms)
						v++
					}
					mu.Unlock()
					if status == 503 {
						time.Sleep(10 * time.Millisecond)
					}
				}
			}(w)
		}
		time.Sleep(250 * time.Millisecond)
		for w := 1; w <= 2; w++ {
			emergency.Add(1)
			go func(w int) {
				defer emergency.Done()
				for i := 0; i < requests/2; i++ {
					ms, status, err := send("/sos", map[string]any{"deviceNo": fmt.Sprintf("WATCH%03d", w), "secret": testSecret, "bindingVersion": 1, "requestId": fmt.Sprintf("mixed-sos-%d-%d", w, i)})
					if err != nil || status != 200 {
						fail(fmt.Errorf("SOS status=%d: %v", status, err))
						return
					}
					mu.Lock()
					sosMS = append(sosMS, ms)
					mu.Unlock()
					time.Sleep(10 * time.Millisecond)
				}
			}(w)
		}
	}

	emergency.Wait()
	close(stop)
	writers.Wait()
	stopFeedback()
	feedbackWG.Wait()
	elapsed := time.Since(start).Seconds()
	storageAfter := readStorageTuningCounters(t, pool.DB, storageArm)
	logStorageTuningCounters(t, storageArm, storageBefore, storageAfter)
	engineTrace.end(t, pool.DB)
	endMixedPSFileTrace(t, pool.DB, psTrace)
	if physical {
		endPhysical = mixedPhysicalGauges(t, pool.DB)
		endFiles = mixedTableFileBytes(t, pool.DB)
	}
	if authMix {
		after = readMixedDBSnapshot(t, pool.DB)
		if after.commits <= before.commits || len(after.buckets) == 0 {
			t.Fatal("missing Performance Schema COMMIT samples; use an isolated server with digest capacity")
		}
	}
	if firstErr != nil {
		t.Fatal(firstErr)
	}
	if dailyMode != "" {
		checkMixedDailyBackground(t, h)
		t.Logf("MIXED_DAILY_REFRESH mode=%s cycles=%d cycle_ms=%v rows=32", dailyMode, len(dailyMS), dailyMS)
	}
	if physical {
		logMixedPhysicalWrite(t, pool.DB, before, after, initialPhysical, endPhysical, initialFiles, endFiles)
	}
	if autoextend != "" {
		logMixedTablespaceSizes(t, pool.DB, "after", autoextend)
	}
	if fixed {
		binlogAfter := readRotationBinlogPosition(t, pool.DB)
		if binlogBefore.file != binlogAfter.file || binlogAfter.pos < binlogBefore.pos {
			t.Fatal("binlog rotated during measured interval")
		}
		t.Logf("FIXED_BINLOG bytes=%d", binlogAfter.pos-binlogBefore.pos)
		if dir := os.Getenv("MIXED_BINLOG_BATCH"); dir != "" {
			exportBinlogBoundaries(t, pool.DB, dir, binlogBefore, binlogAfter)
		}
		if offered != workers*(requests/2*120/100) || offered != len(healthMS)+rejected+dropped || sosOffered != requests || sosOffered != len(sosMS)+sosDropped {
			t.Fatalf("fixed arrival accounting: health=%d success=%d rejected=%d dropped=%d SOS=%d success=%d dropped=%d", offered, len(healthMS), rejected, dropped, sosOffered, len(sosMS), sosDropped)
		}
		t.Logf("FIXED offered=%d completed=%d rejected=%d queue_dropped=%d sos_offered=%d sos_dropped=%d feedback=%v start_gate=%v changes=%v", offered, len(healthMS), rejected, dropped, sosOffered, sosDropped, feedback, startFeedback, controller.changes)
	}
	if (!fixed && len(sosMS) != requests) || len(sosMS) == 0 || len(healthMS) == 0 {
		t.Fatalf("missing work: SOS=%d health=%d", len(sosMS), len(healthMS))
	}
	var incidents, changes int
	if err := pool.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM care_incident").Scan(&incidents); err != nil || incidents != len(sosMS) {
		t.Fatalf("durable incidents=%d err=%v", incidents, err)
	}
	if err := pool.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM health_change").Scan(&changes); err != nil || int64(changes) != int64(len(healthMS)*batchSize)-duplicateSamples.Load() {
		t.Fatalf("durable changes=%d ack=%d err=%v", changes, len(healthMS)*batchSize, err)
	}
	stats := func(v []float64) map[string]float64 {
		sort.Float64s(v)
		p := func(n int) float64 { return v[(len(v)*n+99)/100-1] }
		return map[string]float64{"p50_ms": p(50), "p95_ms": p(95), "p99_ms": p(99), "max_ms": v[len(v)-1]}
	}
	if burst {
		var nonces int
		if err := pool.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM device_request_nonces").Scan(&nonces); err != nil || nonces != len(healthMS)+len(sosMS) {
			t.Fatalf("nonce accounting %d health=%d sos=%d err=%v", nonces, len(healthMS), len(sosMS), err)
		}
		groups := healthGroupMetric("yihe_health_group_commits_total") - groupBefore
		fallbacks := healthGroupMetric("yihe_health_group_fallback_total") - fallbackBefore
		t.Logf("MIXED_GROUP groups=%.0f fallbacks=%.0f duplicate_samples=%d durable_samples=%d nonces=%d budget_denied=%.0f recheck_denied=%.0f", groups, fallbacks, duplicateSamples.Load(), changes, nonces, healthGroupMetric("yihe_health_group_budget_denied_total")-budgetBefore, healthGroupMetric("yihe_health_group_budget_recheck_denied_total")-recheckBefore)
	}
	if traceSync {
		spansJSON, err := json.Marshal(commitSpans)
		if err != nil || len(commitSpans) == 0 {
			t.Fatalf("missing commit spans: %v", err)
		}
		t.Logf("MIXED_COMMIT_SPANS %s", spansJSON)
	}
	if warmLatest && (compactMode == "packed" || compactMode == "slab") {
		var size, count, refs int64
		if err := pool.QueryRowContext(t.Context(), "SELECT COALESCE(SUM(OCTET_LENGTH(payload_cipher)),0),COUNT(*),COALESCE(SUM(payload_cipher=0x01),0) FROM health_sample_latest").Scan(&size, &count, &refs); err != nil {
			t.Fatal(err)
		}
		if count == 0 || (latestRef && refs != count) || (!latestRef && refs != 0) {
			t.Fatalf("unexpected latest reference counts %d/%d", refs, count)
		}
		if latestRef {
			if err := health.VerifyLatestReferences(t.Context(), pool.DB, h.Box); err != nil {
				t.Fatal(err)
			}
		}
		t.Logf("MIXED_LATEST_STORAGE ref=%t bytes=%d rows=%d references=%d", latestRef, size, count, refs)
	}
	if compactMode != "" {
		var size, count, binaryCount int64
		if err := pool.QueryRowContext(t.Context(), "SELECT COALESCE(SUM(OCTET_LENGTH(payload_cipher)),0),COUNT(*),COALESCE(SUM(LEFT(payload_cipher,1)=0x02),0) FROM health_change").Scan(&size, &count, &binaryCount); err != nil {
			t.Fatal(err)
		}
		if count == 0 || (compactMode != "text" && binaryCount != count) || (compactMode == "text" && binaryCount != 0) {
			t.Fatalf("invalid history encoding counts: %d/%d", binaryCount, count)
		}
		t.Logf("MIXED_COMPACT_HISTORY arm=%s bytes=%d rows=%d binary=%d", compactMode, size, count, binaryCount)
	}
	if existingUpdate && len(phases["health.health_current_update"]) == 0 {
		t.Fatal("existing update experiment did not execute")
	}
	if len(phases) > 0 {
		stageStats := make(map[string]any, len(phases))
		for k, v := range phases {
			stageStats[k] = map[string]any{"count": len(v), "latency": stats(v)}
		}
		phaseJSON, err := json.Marshal(stageStats)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("MIXED_PHASES %s", phaseJSON)
	}
	if authMix {
		if len(profileMS) == 0 || len(loginMS) == 0 {
			t.Fatal("mixed authentication workload did not complete")
		}
		authOut, _ := json.Marshal(map[string]any{"profiles": len(profileMS), "profile": stats(profileMS), "profile_rejected": profileRejected, "logins": len(loginMS), "login": stats(loginMS), "login_rejected": loginRejected, "database": after.delta(before)})
		t.Logf("MIXED_AUTH_DB %s", authOut)
	}
	out, _ := json.Marshal(map[string]any{"variant": os.Getenv("PERF_AB_VARIANT"), "workers": workers, "warm_latest": warmLatest, "batch_size": batchSize, "sos_count": len(sosMS), "sos": stats(sosMS), "health_count": len(healthMS), "health": stats(healthMS), "health_rejected": rejected, "health_samples_per_second": float64(changes) / elapsed, "elapsed_seconds": elapsed, "pool_wait_count": pool.Stats().WaitCount, "pool_wait_ms": float64(pool.Stats().WaitDuration) / float64(time.Millisecond)})
	t.Logf("MIXED_SOS_AB %s", out)
}
