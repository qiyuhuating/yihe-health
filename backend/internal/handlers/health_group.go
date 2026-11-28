package handlers

import (
	"context"
	"database/sql"
	"errors"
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
func (a *healthWriteAdmission) takeHealthGroup(req *healthBatchRequest, batch *health.PreparedBatch) (*healthWriteWaiter, health.PreparedBatch) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.urgent[req.DeviceNo] != 0 || a.urgentCount != 0 {
		return nil, health.PreparedBatch{}
	}
	for _, w := range a.waiters {
		if w.device != req.DeviceNo {
			continue
		}
		if w.joined || w.ctx.Err() != nil || !time.Now().Before(w.deadline) || w.upload == nil || len(w.owner) != 0 {
			return nil, health.PreparedBatch{}
		}
		peer := w.upload.req
		if peer.Secret != req.Secret || peer.BindingVersion != req.BindingVersion {
			return nil, health.PreparedBatch{}
		}
		combined, ok := health.JoinFreshBatches(batch, w.upload.batch)
		if !ok {
			return nil, health.PreparedBatch{}
		}
		w.joined = true
		return w, combined
	}
	return nil, health.PreparedBatch{}
}

// Fallback preserves the original waiter and queue order. Only successful
// COMMIT (or terminal unknown outcome) removes the follower from admission.
func (a *healthWriteAdmission) finishHealthGroup(w *healthWriteWaiter, result *healthGroupResult) {
	a.mu.Lock()
	defer a.mu.Unlock()
	w.joined = false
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
	response.OK(w, map[string]any{"writeRevision": result.cursor, "accepted": len(req.Samples), "duplicates": 0})
}

// The leader already owns the device row and has revalidated credentials.
// Both members independently verified HMAC at ingress. A savepoint isolates
// nonce replay, duplicate/conflict and any precommit error. No fallback after
// a failed/unknown COMMIT. The caller keeps the device/owner reservation.
func (h *Handler) tryHealthGroup(ctx context.Context, tx *sql.Tx, d *healthDevice, o health.Owner, peer *healthWriteWaiter, combined *health.PreparedBatch) (int64, bool, error) {
	h.healthWrites.mu.Lock()
	urgent := h.healthWrites.urgent[d.No] != 0
	h.healthWrites.mu.Unlock()
	if peer.ctx.Err() != nil || urgent {
		return 0, false, nil
	}
	if _, err := tx.ExecContext(ctx, "SAVEPOINT health_group"); err != nil {
		return 0, false, err
	}
	fallback := func() (int64, bool, error) {
		if _, err := tx.ExecContext(ctx, "ROLLBACK TO SAVEPOINT health_group"); err != nil {
			return 0, false, err
		}
		if _, err := tx.ExecContext(ctx, "RELEASE SAVEPOINT health_group"); err != nil {
			return 0, false, err
		}
		observability.Default.Add("yihe_health_group_fallback_total", 1)
		return 0, false, nil
	}
	if ok, err := persistSignedDeviceNonce(ctx, tx, d.ID); err != nil || !ok {
		return fallback()
	}
	peerCtx := ctx
	if nonce, ok := peer.ctx.Value(signedDeviceContextKey{}).(signedDeviceNonce); ok {
		peerCtx = context.WithValue(ctx, signedDeviceContextKey{}, nonce)
	} else {
		peerCtx = context.WithValue(ctx, signedDeviceContextKey{}, struct{}{})
	}
	if ok, err := persistSignedDeviceNonce(peerCtx, tx, d.ID); err != nil || !ok {
		return fallback()
	}
	cursor, _, err := combined.SaveProtected(ctx, tx, o, h.Box)
	if err != nil {
		return fallback()
	}
	if _, err = tx.ExecContext(ctx, "RELEASE SAVEPOINT health_group"); err != nil {
		return 0, false, err
	}
	return cursor, true, nil
}

func writeHealthCommitUnknown(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "1")
	response.Error(w, http.StatusServiceUnavailable, "HEALTH_COMMIT_UNKNOWN", "提交结果待确认，请保留原采样版本并使用新随机数重试")
}

var errGroupCommitUnknown = errors.New("health group commit outcome unknown; retry samples with a fresh nonce")
