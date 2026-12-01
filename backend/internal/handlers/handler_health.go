package handlers

import (
	"database/sql"
	"errors"
	"net/http"
	"time"
	"yihe-care/internal/config"

	"yihe-care/internal/devicecredential"
	"yihe-care/internal/deviceworkflow"
	"yihe-care/internal/health"
	"yihe-care/internal/observability"
	"yihe-care/internal/response"
)

func (h *Handler) routeHealth(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/device/healthBatch", h.healthBatch)
	mux.HandleFunc("POST /api/v1/health/changes", h.healthChanges)
	mux.HandleFunc("POST /api/v1/health/statistics", h.healthStatistics)
	mux.HandleFunc("POST /api/v1/health/latest", h.healthLatest)
	mux.HandleFunc("POST /api/v1/health/baseline", h.healthBaseline)
}

func checkHealthDeviceCredential(w http.ResponseWriter, supplied, stored string, status *int) bool {
	switch devicecredential.Check(supplied, stored, status) {
	case devicecredential.InvalidSecret:
		hwFail(w, "DEVICE_AUTH_FAILED", "设备号或密钥不正确")
		return false
	case devicecredential.Disabled:
		hwFail(w, "DEVICE_DISABLED", "设备已停用")
		return false
	}
	return true
}

func (h *Handler) healthBatch(w http.ResponseWriter, r *http.Request) {
	// Owner-first is opt-in only. All old-version writers must be stopped and
	// drained before enabling it: mixed device->owner and owner->device lock
	// ordering across replicas can produce InnoDB deadlocks.
	lateLock := h.Cfg.Requests.HealthLateLock
	if !h.Cfg.Requests.Loaded {
		lateLock = config.Enabled("HEALTH_LATE_DEVICE_LOCK")
	}
	h.healthBatchWithLockOrder(w, r, lateLock)
}

// healthBatchWithLockOrder preserves the original write/revision contract but
// can delay the device-row lock until the final binding/secret revalidation.
// Never enable owner-first concurrently with an old device-first writer.
func (h *Handler) healthBatchWithLockOrder(w http.ResponseWriter, r *http.Request, lateDeviceLock bool) {
	r, _, signedOK := h.prepareSignedDeviceRequest(w, r)
	if !signedOK {
		return
	}
	var req healthBatchRequest
	if !decodeHealthBatch(w, r, &req) {
		return
	}
	batch, ok := prepareHealthUpload(w, &req)
	if !ok {
		return
	}
	ctx := r.Context()
	trace := observability.TransactionTraceFrom(ctx)
	start := trace.Start()
	groupEnabled := h.Cfg.Requests.HealthGroup
	if !h.Cfg.Requests.Loaded {
		groupEnabled = config.Enabled("YIHE_HEALTH_GROUP")
	}
	groupEnabled = groupEnabled && !lateDeviceLock && h.sosPriorityEnabled()
	adaptive := h.Cfg.Requests.HealthGroupAdaptive
	if !h.Cfg.Requests.Loaded {
		adaptive = config.Setting("YIHE_HEALTH_GROUP_ADAPTIVE") != "0"
	}
	adaptive = adaptive && groupEnabled
	var timing healthGroupTiming
	if adaptive {
		timing.units = batch.GroupWorkUnits()
		originalTrace := trace
		ctx = observability.WithTransactionTrace(ctx, func(stage string, d time.Duration) {
			switch stage {
			case "health_history_encode", "health_history_insert":
				timing.history += d
			case "health_owner_lock", "health_sample_lookup", "health_selection":
				timing.preflight += d
			}
			if originalTrace != nil {
				originalTrace(stage, d)
			}
		})
		trace = observability.TransactionTraceFrom(ctx)
	}
	var upload *queuedHealthUpload
	if groupEnabled {
		upload = &queuedHealthUpload{req: &req, batch: &batch}
	}
	acquired, groupResult := h.healthWrites.acquireUpload(ctx, req.DeviceNo, upload)
	trace.End("admission", start)
	if groupResult != nil {
		writeHealthGroupResult(w, &req, groupResult)
		return
	}
	if !acquired {
		healthWriteBusy(w)
		return
	}
	admitted := true
	defer func() {
		if admitted {
			h.healthWrites.release(req.DeviceNo)
		}
	}()
	// This read is advisory: the locked device row still authorizes every
	// write. Resolve the owner before BEGIN so conflicting devices can queue
	// without holding transaction connections.
	start = trace.Start()
	var d *healthDevice
	if !lateDeviceLock {
		d = h.healthHints.get(req.DeviceNo, req.Secret, req.BindingVersion, time.Now())
	}
	hinted := d != nil
	committed := false
	defer func() {
		if hinted && !committed {
			h.healthHints.remove(req.DeviceNo)
		}
	}()
	var err error
	if d == nil {
		var code, msg string
		d, code, msg, err = h.healthDeviceAuth(ctx, h.DB, req.DeviceNo, req.Secret, "设备已停用")
		if internalError(w, err) {
			return
		}
		if d == nil {
			hwFail(w, code, msg)
			return
		}
	}
	if d.No != req.DeviceNo {
		hwFail(w, "DEVICE_AUTH_FAILED", "设备号或密钥不正确，或设备已停用")
		return
	}
	if req.BindingVersion < d.HealthEpoch {
		response.Error(w, http.StatusConflict, string(deviceworkflow.EpochExpired), "绑定纪元已过期，请重新登录并清理旧纪元采样")
		return
	}
	if d.OldID == nil || d.HealthEpoch != req.BindingVersion {
		response.Error(w, http.StatusConflict, string(deviceworkflow.BindingChanged), "绑定已变化，请重新登录；旧绑定数据不能归入新老人")
		return
	}
	expectedOwner, expectedDevice := *d.OldID, d.ID
	batch.PrepareOwner(health.Owner{OldID: expectedOwner, DeviceID: &d.ID, Epoch: d.HealthEpoch})
	trace.End("authenticate_prepare", start)
	start = trace.Start()
	admitted = h.healthWrites.claimOwner(ctx, req.DeviceNo, expectedOwner)
	trace.End("owner_admission", start)
	if !admitted {
		healthWriteBusy(w)
		return
	}
	priority := h.sosPriorityEnabled()
	var peer *healthWriteWaiter
	var combined health.PreparedBatch
	var committedGroup *healthGroupResult
	if groupEnabled {
		peer, combined = h.healthWrites.takeHealthGroup(&req, &batch, adaptive)
	}
	if peer != nil {
		combined.PrepareOwner(health.Owner{OldID: expectedOwner, DeviceID: &d.ID, Epoch: d.HealthEpoch})
	}
	defer func() {
		if peer != nil {
			h.healthWrites.finishHealthGroup(peer, committedGroup)
		}
	}()
	var tx *sql.Tx
	var conn *sql.Conn
	if priority {
		tx, conn, err = h.healthWrites.beginPriorityTx(ctx, h.DB.DB, req.DeviceNo, lateDeviceLock)
		if errors.Is(err, errHealthWriteBusy) {
			healthWriteBusy(w)
			return
		}
	} else {
		start = trace.Start()
		tx, err = h.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
		trace.End("pool_begin", start)
	}
	if internalError(w, err) {
		return
	}
	if conn != nil {
		defer conn.Close()
	}
	defer tx.Rollback()
	// In experimental late-lock mode, perform the expensive sample write
	// under the owner-clock lock before locking the device row. Revalidate the
	// full device binding under FOR UPDATE before committing anything.
	start = trace.Start()
	if !lateDeviceLock {
		if hinted {
			// Resolve by the current natural key, not a potentially recycled ID.
			d, err = scanHealthDevice(tx.QueryRowContext(ctx, `SELECT `+healthDeviceCols+` FROM device WHERE device_no=? FOR UPDATE`, req.DeviceNo))
		} else {
			d, err = scanHealthDevice(tx.QueryRowContext(ctx, `SELECT `+healthDeviceCols+` FROM device WHERE device_id=? FOR UPDATE`, d.ID))
		}
		if errors.Is(err, sql.ErrNoRows) {
			hwFail(w, "DEVICE_AUTH_FAILED", "设备号或密钥不正确")
			return
		}
		if internalError(w, err) {
			return
		}
	}
	lockStart := trace.Start()
	trace.End("bound_device_lock", start)
	if adaptive && peer != nil {
		timing.units = combined.GroupWorkUnits()
	}
	start = trace.Start()
	if d.No != req.DeviceNo {
		hwFail(w, "DEVICE_AUTH_FAILED", "设备号或密钥不正确，或设备已停用")
		return
	}
	if !checkHealthDeviceCredential(w, req.Secret, d.Secret, d.Status) {
		return
	}
	if req.BindingVersion < d.HealthEpoch {
		response.Error(w, http.StatusConflict, string(deviceworkflow.EpochExpired), "绑定纪元已过期，请重新登录并清理旧纪元采样")
		return
	}
	if d.ID != expectedDevice || d.OldID == nil || *d.OldID != expectedOwner || d.HealthEpoch != req.BindingVersion {
		response.Error(w, http.StatusConflict, string(deviceworkflow.BindingChanged), "绑定已变化，请重新登录；旧绑定数据不能归入新老人")
		return
	}
	owner := health.Owner{OldID: expectedOwner, DeviceID: &d.ID, Epoch: d.HealthEpoch}
	var cursor int64
	var duplicates int
	grouped := false
	if peer != nil {
		cursor, grouped, err = h.tryHealthGroup(ctx, tx, d, owner, peer, &combined, lockStart)
		if internalError(w, err) {
			return
		}
		if !grouped {
			if adaptive {
				timing.units = batch.GroupWorkUnits()
			}
			h.healthWrites.finishHealthGroup(peer, nil)
			peer = nil
		}
	}
	if !grouped {
		// The nonce and accepted samples share the same commit.
		if !lateDeviceLock {
			nonceStart := trace.Start()
			ok := acceptSignedDeviceNonce(w, ctx, tx, d.ID)
			trace.End("health_nonce_single", nonceStart)
			if !ok {
				return
			}
		}
		cursor, duplicates, err = batch.SaveProtected(ctx, tx, owner, h.Box)
		if err != nil {
			if errors.Is(err, health.ErrConflict) {
				conflict409(w, err.Error())
			} else {
				response.Error500(w, logInternalError(err))
			}
			return
		}
	}
	if lateDeviceLock {
		// An SOS may finish while this upload holds only the owner clock.
		// Never wait for a pending SOS under that clock: a daily reader could
		// hold the resident lock while waiting for us, forming a wait cycle.
		// Roll back and let the device retry the original batch.
		if priority && !h.healthWrites.beginTransaction(req.DeviceNo, true) {
			healthWriteBusy(w)
			return
		}
		locked, lockErr := scanHealthDevice(tx.QueryRowContext(ctx, `SELECT `+healthDeviceCols+` FROM device WHERE device_id=? FOR UPDATE`, d.ID))
		if internalError(w, lockErr) {
			return
		}
		d = locked
		if d.No != req.DeviceNo {
			hwFail(w, "DEVICE_AUTH_FAILED", "设备号或密钥不正确")
			return
		}
		if !checkHealthDeviceCredential(w, req.Secret, d.Secret, d.Status) {
			return
		}
		if req.BindingVersion < d.HealthEpoch {
			response.Error(w, http.StatusConflict, string(deviceworkflow.EpochExpired), "绑定纪元已过期，请重新登录并清理旧纪元采样")
			return
		}
		if d.OldID == nil || *d.OldID != expectedOwner || d.HealthEpoch != req.BindingVersion {
			response.Error(w, http.StatusConflict, string(deviceworkflow.BindingChanged), "绑定已变化，请重新登录；旧绑定数据不能归入新老人")
			return
		}
		if !acceptSignedDeviceNonce(w, ctx, tx, d.ID) {
			return
		}
	}
	touchStart := trace.Start()
	err = touchHealthDevice(ctx, tx, d.ID, time.Now())
	trace.End("health_device_touch", touchStart)
	if internalError(w, err) {
		return
	}
	trace.End("business_sql", start)
	start = trace.Start()
	err = tx.Commit()
	var commitElapsed, lockElapsed time.Duration
	if trace != nil {
		ended := time.Now()
		commitElapsed = ended.Sub(start)
		lockElapsed = ended.Sub(lockStart)
	}
	if grouped {
		if err == nil {
			committedGroup = &healthGroupResult{cursor: cursor}
		} else {
			committedGroup = &healthGroupResult{err: errGroupCommitUnknown}
		}
	}
	if err == nil && priority {
		// The physical device row lock has been released. Do not keep an SOS
		// waiting while recording diagnostics or publishing a projection.
		h.healthWrites.finishTransaction(req.DeviceNo)
		conn.Close()
	}
	if adaptive {
		timing.hold = lockElapsed
		timing.commit = commitElapsed
		h.healthWrites.observeGroupCost(grouped, timing)
	}
	if trace != nil {
		if !lateDeviceLock {
			if grouped {
				trace("health_group_lock_hold", lockElapsed)
			} else {
				trace("health_single_lock_hold", lockElapsed)
			}
		}
		trace("commit", commitElapsed)
	}
	if err != nil && grouped {
		h.healthWrites.finishHealthGroup(peer, &healthGroupResult{err: errGroupCommitUnknown})
		peer = nil
		logInternalError(err)
		writeHealthCommitUnknown(w)
		return
	}
	if internalError(w, err) {
		return
	}
	start = trace.Start()
	committed = true
	if !lateDeviceLock {
		h.healthHints.put(d, time.Now())
	}
	// Enqueue derived work before releasing the owner domain so local commits
	// preserve order. The worker never holds a DB connection or a write slot.
	if grouped {
		samples := make([]health.Sample, 0, len(req.Samples)+len(peer.upload.req.Samples))
		samples = append(samples, req.Samples...)
		samples = append(samples, peer.upload.req.Samples...)
		h.advanceCoreAfterCommit(owner, &combined, samples)
		h.healthWrites.finishHealthGroup(peer, &healthGroupResult{cursor: cursor})
		cursor -= int64(len(peer.upload.req.Samples))
		peer = nil
		observability.Default.Add("yihe_health_group_commits_total", 1)
	} else {
		h.advanceCoreAfterCommit(owner, &batch, req.Samples)
	}
	trace.End("post_commit_projection", start)
	h.healthWrites.release(req.DeviceNo)
	admitted = false
	// This is a write acknowledgement, not the client's read cursor.
	response.OK(w, map[string]any{"writeRevision": cursor, "accepted": len(req.Samples), "duplicates": duplicates})
}

func (h *Handler) healthChanges(w http.ResponseWriter, r *http.Request) {
	var req struct {
		OldID int64 `json:"oldId"`
		After int64 `json:"after"`
		Limit int   `json:"limit"`
	}
	if !decodeHealth(w, r, &req) {
		return
	}
	if req.After < 0 || req.After > health.MaxRevision || req.Limit < 0 || req.Limit > 200 {
		write400(w, "游标或分页参数无效")
		return
	}
	if req.Limit == 0 {
		req.Limit = 100
	}
	p, ok := principalOr401(w, r)
	if !ok {
		return
	}
	oldID := req.OldID
	if oldID == 0 {
		oldID = p.OldID
	}
	// The scoped transaction below checks current family ownership.
	tx, ok := h.beginScopedHealthRead(w, r, oldID)
	if !ok {
		return
	}
	defer tx.Rollback()
	changes, err := health.ListChanges(r.Context(), tx, oldID, req.After, req.Limit, h.Box)
	if internalError(w, err) || internalError(w, tx.Commit()) {
		return
	}
	response.OK(w, map[string]any{
		"changes": changes.Items, "nextCursor": changes.NextCursor,
		"hasMore": changes.HasMore, "oldId": oldID,
	})
}

type healthBatchRequest struct {
	DeviceNo       string          `json:"deviceNo"`
	Secret         string          `json:"secret"`
	BindingVersion int64           `json:"bindingVersion"`
	Samples        []health.Sample `json:"samples"`
}

func prepareHealthUpload(w http.ResponseWriter, req *healthBatchRequest) (health.PreparedBatch, bool) {
	if len(req.Samples) < 1 || len(req.Samples) > 200 {
		write400(w, "每批须为 1–200 条采样")
		return health.PreparedBatch{}, false
	}
	batch, err := health.PrepareDeviceBatch(req.DeviceNo, req.Samples)
	if err != nil {
		if errors.Is(err, health.ErrSourceDeviceMismatch) {
			write400(w, "采样来源设备与认证设备不一致")
		} else {
			write400(w, err.Error())
		}
		return health.PreparedBatch{}, false
	}
	return batch, true
}
