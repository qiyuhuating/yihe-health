package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"yihe-care/internal/observability"

	"yihe-care/internal/health"
)

func TestHealthGroupSignedHTTPMySQL(t *testing.T) {
	t.Setenv("YIHE_HEALTH_GROUP", "1")
	t.Setenv("YIHE_HEALTH_GROUP_ADAPTIVE", "0")
	t.Setenv("YIHE_SOS_PRIORITY", "1")
	t.Setenv("YIHE_REQUIRE_SIGNED_DEVICE", "1")
	t.Setenv("HEALTH_LATE_DEVICE_LOCK", "0")
	p := testDatabase(t)
	seedDevice(t, p)
	h := testHandler(t, p)
	const device = "WATCH001"
	const path = "/api/v1/device/healthBatch"
	mux := http.NewServeMux()
	h.routeHealth(mux)
	body := func(version int64, value float64) map[string]any {
		b := healthLockOrderBody("grouped")
		s := b["samples"].([]health.Sample)
		s[0].Version = version
		s[0].Value = health.Number(value)
		return b
	}
	request := func(version int64, value float64, nonce string) *http.Request {
		return signedTestRequest(t, path, body(version, value), nonce, time.Now()).WithContext(t.Context())
	}
	count := func(table string) int {
		t.Helper()
		var n int
		if err := p.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM "+table).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	wait := func(n int) {
		t.Helper()
		deadline := time.Now().Add(time.Second)
		for time.Now().Before(deadline) {
			h.healthWrites.mu.Lock()
			v := len(h.healthWrites.waiters)
			h.healthWrites.mu.Unlock()
			if v == n {
				return
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatal("queue waiters", n)
	}
	send := func(r *http.Request) chan *httptest.ResponseRecorder {
		ch := make(chan *httptest.ResponseRecorder, 1)
		go func() { w := httptest.NewRecorder(); mux.ServeHTTP(w, r); ch <- w }()
		return ch
	}
	receive := func(ch chan *httptest.ResponseRecorder) *httptest.ResponseRecorder {
		t.Helper()
		select {
		case w := <-ch:
			return w
		case <-time.After(4 * time.Second):
			t.Fatal("missing HTTP response")
			return nil
		}
	}
	pair := func(first, second *http.Request) (*httptest.ResponseRecorder, *httptest.ResponseRecorder) {
		t.Helper()
		if !h.healthWrites.acquire(t.Context(), device) {
			t.Fatal("hold device")
		}
		a := send(first)
		wait(1)
		b := send(second)
		wait(2)
		h.healthWrites.release(device)
		return receive(a), receive(b)
	}
	assert := func(w *httptest.ResponseRecorder, status int, duplicates int) int64 {
		t.Helper()
		if w.Code != status {
			t.Fatalf("HTTP %d want %d: %s", w.Code, status, w.Body.String())
		}
		if status != 200 {
			return 0
		}
		var v struct {
			WriteRevision        int64
			Accepted, Duplicates int
			ReturnCode           string
		}
		if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil || v.Accepted != 1 || v.Duplicates != duplicates || v.ReturnCode != "1111" {
			t.Fatal("ack", v, err)
		}
		return v.WriteRevision
	}
	nonce := func(n int) string { return fmt.Sprintf("group-http-nonce-%010d", n) }
	beforeGroups := healthGroupMetric("yihe_health_group_commits_total")
	a, b := pair(request(1, 71, nonce(1)), request(2, 72, nonce(2)))
	if healthGroupMetric("yihe_health_group_commits_total")-beforeGroups != 1 {
		t.Fatal("no actual grouped commit")
	}
	r1, r2 := assert(a, 200, 0), assert(b, 200, 0)
	if r2 != r1+1 || count("health_change") != 2 || count("health_sample") != 1 || count("device_request_nonces") != 2 {
		t.Fatal("group atomic persistence", r1, r2)
	}
	// Same-version conflict must not reject the valid first member or consume
	// the conflicting member's nonce; retry with corrected payload succeeds.
	a, b = pair(request(3, 73, nonce(3)), request(3, 99, nonce(4)))
	assert(a, 200, 0)
	assert(b, 409, 0)
	if count("health_change") != 3 || count("device_request_nonces") != 3 {
		t.Fatal("conflict isolation")
	}
	assert(receive(send(request(4, 74, nonce(4)))), 200, 0)
	a, b = pair(request(5, 75, nonce(5)), request(6, 76, nonce(5)))
	assert(a, 200, 0)
	assert(b, 409, 0)
	if count("health_change") != 5 || count("device_request_nonces") != 5 {
		t.Fatal("nonce isolation")
	}
	// Fresh nonce for the original committed payload is idempotent; the newer
	// upload independently commits. Each response reports its own duplicates.
	a, b = pair(request(5, 75, nonce(6)), request(6, 76, nonce(7)))
	assert(a, 200, 1)
	assert(b, 200, 0)
	if count("health_change") != 6 || count("device_request_nonces") != 7 {
		t.Fatal("retry semantics")
	}
	page, err := health.ListChanges(t.Context(), p, 1, 0, 20, h.Box)
	if err != nil || len(page.Items) != 6 {
		t.Fatal("history", err)
	}
	for i, raw := range page.Items {
		var r health.Record
		if err = json.Unmarshal(raw, &r); err != nil || r.Sample.Version != int64(i+1) {
			t.Fatal("revision order", r, err)
		}
	}
	// Invalid signature is rejected before it ever enters the group queue.
	bad := request(7, 77, nonce(8))
	bad.Header.Set("X-Device-Signature", "00")
	assert(receive(send(bad)), 401, 0)
	if count("device_request_nonces") != 7 {
		t.Fatal("bad signature persisted nonce")
	}
	// Hold both HTTP responses at the actual durable COMMIT boundary.
	reached, resume := make(chan struct{}), make(chan struct{})
	leader := request(7, 77, nonce(8))
	leader = leader.WithContext(observability.WithTransactionTrace(leader.Context(), func(stage string, _ time.Duration) {
		if stage == "commit" {
			close(reached)
			<-resume
		}
	}))
	if !h.healthWrites.acquire(t.Context(), device) {
		t.Fatal("hold device")
	}
	first := send(leader)
	wait(1)
	second := send(request(8, 78, nonce(9)))
	wait(2)
	h.healthWrites.release(device)
	select {
	case <-reached:
	case <-time.After(3 * time.Second):
		close(resume)
		t.Fatal("commit boundary not reached")
	}
	if count("health_change") != 8 || count("device_request_nonces") != 9 {
		close(resume)
		t.Fatal("not durable at commit boundary")
	}
	select {
	case <-first:
		close(resume)
		t.Fatal("leader ack before release")
	case <-second:
		close(resume)
		t.Fatal("follower ack before release")
	default:
	}
	close(resume)
	assert(receive(first), 200, 0)
	assert(receive(second), 200, 0)
	// Simulate the client's lost acknowledgements by retrying with new nonces
	// and unchanged source versions. Neither may append an extra history event.
	assert(receive(send(request(7, 77, nonce(10)))), 200, 1)
	assert(receive(send(request(8, 78, nonce(11)))), 200, 1)
	if count("health_change") != 8 || count("device_request_nonces") != 11 {
		t.Fatal("lost-ack retry")
	}
	// Force an actual database connection failure after business SQL and before
	// COMMIT. No request may obtain a success acknowledgement or auto-retry.
	fault := request(9, 79, nonce(12))
	killResult := make(chan error, 1)
	fault = fault.WithContext(observability.WithTransactionTrace(fault.Context(), func(stage string, _ time.Duration) {
		if stage != "business_sql" {
			return
		}
		var id int64
		deadline := time.Now().Add(time.Second)
		for {
			err := p.QueryRowContext(t.Context(), "SELECT i.trx_mysql_thread_id FROM information_schema.innodb_trx i JOIN performance_schema.threads th ON th.PROCESSLIST_ID=i.trx_mysql_thread_id WHERE th.PROCESSLIST_DB=DATABASE() AND i.trx_rows_modified>0").Scan(&id)
			if err == nil {
				break
			}
			if err != sql.ErrNoRows || time.Now().After(deadline) {
				killResult <- err
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		_, err := p.ExecContext(t.Context(), fmt.Sprintf("KILL CONNECTION %d", id))
		killResult <- err
	}))
	a, b = pair(fault, request(10, 80, nonce(13)))
	select {
	case err := <-killResult:
		if err != nil {
			t.Fatal("kill transaction", err)
		}
	case <-time.After(time.Second):
		t.Fatal("missing commit fault hook")
	}
	assert(a, 503, 0)
	assert(b, 503, 0)
	if !strings.Contains(a.Body.String(), "HEALTH_COMMIT_UNKNOWN") || !strings.Contains(b.Body.String(), "HEALTH_COMMIT_UNKNOWN") {
		t.Fatal("ambiguous commit response", a.Body, b.Body)
	}
	if count("health_change") != 8 || count("device_request_nonces") != 11 {
		t.Fatal("failed commit persisted data")
	}
	a, b = pair(request(9, 79, nonce(14)), request(10, 80, nonce(15)))
	assert(a, 200, 0)
	assert(b, 200, 0)
	if count("health_change") != 10 || count("device_request_nonces") != 13 {
		t.Fatal("failed commit retry")
	}
	t.Log("grouped commit boundary, fresh-nonce lost-ack replay, real precommit connection failure and retry passed")
	// The actual wire-level server COMMIT OK packet is read and discarded,
	// forcing the driver to report an ambiguous outcome despite durable data.
	proxy, armed, observed := healthCommitAckDropPool(t, p)
	h = testHandler(t, proxy)
	mux = http.NewServeMux()
	h.routeHealth(mux)
	fault = request(11, 81, nonce(16))
	fault = fault.WithContext(observability.WithTransactionTrace(fault.Context(), func(stage string, _ time.Duration) {
		if stage == "business_sql" {
			armed.Store(true)
		}
	}))
	a, b = pair(fault, request(12, 82, nonce(17)))
	select {
	case err := <-observed:
		if err != nil {
			t.Fatal("server COMMIT OK", err)
		}
	case <-time.After(time.Second):
		t.Fatal("COMMIT reply not intercepted")
	}
	assert(a, 503, 0)
	assert(b, 503, 0)
	if !strings.Contains(a.Body.String(), "HEALTH_COMMIT_UNKNOWN") || !strings.Contains(b.Body.String(), "HEALTH_COMMIT_UNKNOWN") {
		t.Fatal("lost COMMIT reply status")
	}
	if count("health_change") != 12 || count("device_request_nonces") != 15 {
		t.Fatal("server committed but acknowledgement missing")
	}
	a, b = pair(request(11, 81, nonce(18)), request(12, 82, nonce(19)))
	assert(a, 200, 1)
	assert(b, 200, 1)
	if count("health_change") != 12 || count("device_request_nonces") != 17 {
		t.Fatal("true unknown commit retry appended data")
	}
	t.Log("actual server COMMIT OK dropped on wire: both HTTP 503; durable history and nonces retained, fresh nonce retry idempotent")
	// Existing second-row nonce collision exercises statement rollback, not
	// the same-digest in-memory rejection. First row must not be consumed.
	a, b = pair(request(13, 83, nonce(20)), request(14, 84, nonce(19)))
	assert(a, 200, 0)
	assert(b, 409, 0)
	if count("health_change") != 13 || count("device_request_nonces") != 18 {
		t.Fatal("multi-row nonce statement was not atomic")
	}
	a, b = pair(request(14, 84, nonce(21)), request(15, 85, nonce(22)))
	assert(a, 200, 0)
	assert(b, 200, 0)
	if count("health_change") != 15 || count("device_request_nonces") != 20 {
		t.Fatal("nonce fallback recovery")
	}
	t.Log("existing second nonce collision rolled back both nonce insertions; valid request independently committed")
	// A real signed SOS arrives after group version preflight but before
	// nonce or sample DML. It must force ordinary handling of both uploads.
	mux.HandleFunc("POST /api/v1/device/sos", h.deviceSos)
	planReached, planResume := make(chan struct{}), make(chan struct{})
	var once sync.Once
	late := request(16, 86, nonce(23))
	late = late.WithContext(observability.WithTransactionTrace(late.Context(), func(stage string, _ time.Duration) {
		if stage == "health_selection" {
			once.Do(func() { close(planReached); <-planResume })
		}
	}))
	groupsBefore := healthGroupMetric("yihe_health_group_commits_total")
	if !h.healthWrites.acquire(t.Context(), device) {
		t.Fatal("hold device")
	}
	first = send(late)
	wait(1)
	second = send(request(17, 87, nonce(24)))
	wait(2)
	h.healthWrites.release(device)
	select {
	case <-planReached:
	case <-time.After(2 * time.Second):
		close(planResume)
		t.Fatal("missing group preflight")
	}
	sos := send(signedTestRequest(t, "/api/v1/device/sos", map[string]any{"deviceNo": device, "secret": testSecret, "bindingVersion": 1, "requestId": "sos-during-group-preflight"}, nonce(25), time.Now()).WithContext(t.Context()))
	pendingDeadline := time.Now().Add(time.Second)
	for {
		h.healthWrites.mu.Lock()
		pending := h.healthWrites.urgentCount
		h.healthWrites.mu.Unlock()
		if pending > 0 {
			break
		}
		if time.Now().After(pendingDeadline) {
			close(planResume)
			t.Fatal("SOS did not reach priority admission")
		}
		time.Sleep(time.Millisecond)
	}
	close(planResume)
	assert(receive(first), 200, 0)
	sw := receive(sos)
	if sw.Code != 200 || !strings.Contains(sw.Body.String(), "1111") {
		t.Fatal("SOS after preflight", sw.Code, sw.Body.String())
	}
	peerResponse := receive(second)
	if peerResponse.Code == 503 {
		assert(receive(send(request(17, 87, nonce(24)))), 200, 0)
	} else {
		assert(peerResponse, 200, 0)
	}
	if healthGroupMetric("yihe_health_group_commits_total") != groupsBefore || count("health_change") != 17 || count("device_request_nonces") != 23 || count("care_incident") != 1 {
		t.Fatal("late SOS did not prevent group or preserve durable data")
	}
	t.Log("signed SOS arrived during group preflight: group abandoned before nonce/sample DML, both ordinary uploads and SOS persisted")

}

func healthGroupMetric(name string) float64 {
	w := httptest.NewRecorder()
	observability.Default.ServeHTTP(w, httptest.NewRequest("GET", "/metrics", nil))
	for _, line := range strings.Split(w.Body.String(), "\n") {
		if strings.HasPrefix(line, name+" ") {
			v, _ := strconv.ParseFloat(strings.TrimPrefix(line, name+" "), 64)
			return v
		}
	}
	return 0
}

// A joined follower must not run as a separate upload when its admission
// deadline expires; only the leader's confirmed result can release it.
func TestHealthGroupQueueCompletion(t *testing.T) {
	a := newHealthWriteAdmission()
	ctx := t.Context()
	device := "WATCH001"
	body := healthLockOrderBody("queue-group")
	req := healthBatchRequest{DeviceNo: device, Secret: testSecret, BindingVersion: 1, Samples: body["samples"].([]health.Sample)}
	batch, err := health.PrepareDeviceBatch(device, req.Samples)
	if err != nil {
		t.Fatal(err)
	}
	peerReq := req
	peerReq.Samples = append([]health.Sample(nil), req.Samples...)
	peerReq.Samples[0].Version++
	peerBatch, err := health.PrepareDeviceBatch(device, peerReq.Samples)
	if err != nil {
		t.Fatal(err)
	}
	if !a.acquire(ctx, device) {
		t.Fatal("leader")
	}
	type result struct {
		granted bool
		group   *healthGroupResult
	}
	done := make(chan result, 1)
	peerCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		ok, g := a.acquireUpload(peerCtx, device, &queuedHealthUpload{req: &peerReq, batch: &peerBatch})
		done <- result{ok, g}
	}()
	deadline := time.Now().Add(time.Second)
	for {
		a.mu.Lock()
		n := len(a.waiters)
		a.mu.Unlock()
		if n == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("waiter not queued")
		}
		time.Sleep(time.Millisecond)
	}
	a.mu.Lock()
	a.urgent[device] = 1
	a.urgentCount = 1
	a.mu.Unlock()
	if peer, _ := a.takeHealthGroup(&req, &batch); peer != nil {
		t.Fatal("group bypassed pending SOS")
	}
	a.mu.Lock()
	delete(a.urgent, device)
	a.urgentCount = 0
	a.mu.Unlock()
	peer, _ := a.takeHealthGroup(&req, &batch)
	if peer == nil {
		t.Fatal("missing queued peer")
	}
	cancel()
	select {
	case <-done:
		t.Fatal("joined follower escaped before transaction result")
	case <-time.After(20 * time.Millisecond):
	}
	a.finishHealthGroup(peer, &healthGroupResult{cursor: 2})
	a.release(device)
	select {
	case r := <-done:
		if r.granted || r.group == nil || r.group.cursor != 2 {
			t.Fatal("wrong handoff", r)
		}
	case <-time.After(time.Second):
		t.Fatal("completion blocked")
	}
	if len(a.waiting) != 0 || len(a.waiters) != 0 {
		t.Fatal("queue leak")
	}
}
