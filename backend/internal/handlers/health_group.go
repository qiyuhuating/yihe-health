package handlers

import (
	"context"
	"database/sql"
	"errors"
	mysqlDriver "github.com/go-sql-driver/mysql"
	"net/http"
	"time"

	"yihe-care/internal/health"
	"yihe-care/internal/observability"
	"yihe-care/internal/response"
)

type queuedHealthUpload struct {
	req   *healthBatchRequest
	batch *health.PreparedBatch
}
type healthGroupResult struct {
	cursor int64
	err    error
}

// Called by the current device/owner slot holder. The first waiting request
// for this device is the only candidate; never skip an incompatible member.
func (a *healthWriteAdmission) takeHealthGroup(req *healthBatchRequest, batch *health.PreparedBatch, adaptive ...bool) (*healthWriteWaiter, health.PreparedBatch) {
	useBudget := len(adaptive) > 0 && adaptive[0]
	a.mu.Lock()
	if a.urgentCount != 0 {
		a.mu.Unlock()
		return nil, health.PreparedBatch{}
	}
	var candidate *healthWriteWaiter
	for _, w := range a.waiters {
		if w.device != req.DeviceNo {
			continue
		}
		if !w.joined && w.ctx.Err() == nil && time.Now().Before(w.deadline) && w.upload != nil && len(w.owner) == 0 && w.upload.req.Secret == req.Secret && w.upload.req.BindingVersion == req.BindingVersion {
			candidate = w
		}
		break
	}
	if candidate == nil {
		a.mu.Unlock()
		return nil, health.PreparedBatch{}
	}
	if useBudget {
		leader := batch.GroupWorkUnits()
		total := leader + candidate.upload.batch.GroupWorkUnits()
		if !a.groupBudget.allow(time.Now(), leader, total) {
			a.mu.Unlock()
			observability.Default.Add("yihe_health_group_budget_denied_total", 1)
			return nil, health.PreparedBatch{}
		}
		candidate.adaptiveGroup = true
		candidate.groupLeaderUnits = leader
		candidate.groupTotalUnits = total
		a.groupBudget.active++
	}
	candidate.joined = true
	a.mu.Unlock()
	// Encoding and overlap allocation must not hold the shared admission mutex.
	combined, ok := health.JoinFreshBatches(batch, candidate.upload.batch)
	if !ok {
		a.finishHealthGroup(candidate, nil)
		return nil, health.PreparedBatch{}
	}
	return candidate, combined
}

// Fallback preserves the original waiter and queue order. Only successful
// COMMIT (or terminal unknown outcome) removes the follower from admission.
func (a *healthWriteAdmission) finishHealthGroup(w *healthWriteWaiter, result *healthGroupResult) {
	a.mu.Lock()
	defer a.mu.Unlock()
	w.joined = false
	if w.adaptiveGroup {
		a.groupBudget.active--
		w.adaptiveGroup = false
	}
	if result == nil {
		return
	}
	for i, v := range a.waiters {
		if v == w {
			copy(a.waiters[i:], a.waiters[i+1:])
			a.waiters[len(a.waiters)-1] = nil
			a.waiters = a.waiters[:len(a.waiters)-1]
			break
		}
	}
	w.result = result
	close(w.ready)
}

func writeHealthGroupResult(w http.ResponseWriter, req *healthBatchRequest, result *healthGroupResult) {
	if result.err != nil {
		writeHealthCommitUnknown(w)
		return
	}
	writeHealthUploadResult(w, req, result.cursor, 0)
}

func writeHealthUploadResult(w http.ResponseWriter, req *healthBatchRequest, cursor int64, duplicates int) {
	response.OK(w, map[string]any{"writeRevision": cursor, "accepted": len(req.Samples), "duplicates": duplicates})
}

// The owner clock is locked before preflight, so rejected versions cannot
// race a different replica. No sample/history/nonce DML happens before selection.
// Two signed nonces use one atomic InnoDB INSERT (not INSERT IGNORE). Duplicate
// key rolls back that statement; other SQL errors abort the entire transaction.
func (h *Handler) tryHealthGroup(ctx context.Context, tx *sql.Tx, d *healthDevice, o health.Owner, peer *healthWriteWaiter, combined *health.PreparedBatch, lockStart time.Time) (int64, bool, error) {
	trace := observability.TransactionTraceFrom(ctx)
	if !h.healthWrites.groupMayProceed(peer, lockStart, false) {
		return 0, false, nil
	}
	cursor, _, err := combined.SaveProtectedGroup(ctx, tx, o, h.Box, func() (bool, error) {
		// The preflight may have blocked on the resident clock, or an SOS may
		// have arrived. Re-evaluate the actual elapsed device lock time now.
		if !h.healthWrites.groupMayProceed(peer, lockStart, true) {
			return false, nil
		}
		started := trace.Start()
		accepted, err := persistHealthGroupNonces(ctx, peer.ctx, tx, d.ID)
		trace.End("health_nonce_group", started)
		return accepted, err
	})
	if errors.Is(err, health.ErrConflict) || errors.Is(err, health.ErrGroupDuplicate) || errors.Is(err, health.ErrGroupDeclined) {
		observability.Default.Add("yihe_health_group_fallback_total", 1)
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	return cursor, true, nil
}

func (a *healthWriteAdmission) groupMayProceed(peer *healthWriteWaiter, lockStart time.Time, afterPlan bool) bool {
	now := time.Now()
	a.mu.Lock()
	defer a.mu.Unlock()
	if peer.ctx.Err() != nil || !now.Before(peer.deadline) || a.urgentCount != 0 {
		return false
	}
	if !peer.adaptiveGroup {
		return true
	}
	if lockStart.IsZero() || !a.groupBudget.fits(now, peer.groupLeaderUnits, peer.groupTotalUnits, now.Sub(lockStart), afterPlan) {
		observability.Default.Add("yihe_health_group_budget_recheck_denied_total", 1)
		return false
	}
	return true
}

func persistHealthGroupNonces(ctx, peer context.Context, tx *sql.Tx, deviceID int64) (bool, error) {
	first, a := ctx.Value(signedDeviceContextKey{}).(signedDeviceNonce)
	second, b := peer.Value(signedDeviceContextKey{}).(signedDeviceNonce)
	if !a && !b {
		return true, nil
	}
	if !a {
		return persistSignedDeviceNonce(context.WithValue(ctx, signedDeviceContextKey{}, second), tx, deviceID)
	}
	if !b {
		return persistSignedDeviceNonce(ctx, tx, deviceID)
	}
	if first.digest == second.digest {
		return false, nil
	}
	_, err := tx.ExecContext(ctx, "INSERT INTO device_request_nonces(device_id,nonce_digest,expires_at) VALUES(?,?,?),(?,?,?)", deviceID, first.digest[:], first.expiresAt, deviceID, second.digest[:], second.expiresAt)
	if err == nil {
		return true, nil
	}
	var duplicate *mysqlDriver.MySQLError
	if errors.As(err, &duplicate) && duplicate.Number == 1062 {
		return false, nil
	}
	return false, err
}

func writeHealthCommitUnknown(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "1")
	response.Error(w, http.StatusServiceUnavailable, "HEALTH_COMMIT_UNKNOWN", "提交结果待确认，请保留原采样版本并使用新随机数重试")
}

var errGroupCommitUnknown = errors.New("health group commit outcome unknown; retry samples with a fresh nonce")
