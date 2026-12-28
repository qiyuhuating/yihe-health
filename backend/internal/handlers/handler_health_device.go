package handlers

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"time"

	"yihe-care/internal/devicecredential"
	"yihe-care/internal/deviceworkflow"
	"yihe-care/internal/health"
	"yihe-care/internal/response"
)

// Health writes need six authoritative fields, not the UI profile, coordinates,
// counters or application metadata. Keep the same lookup keys, row-lock order,
// and credential policy as the full device repository.
type healthDevice struct {
	ID          int64
	No, Secret  string
	OldID       *int64
	Status      *int
	HealthEpoch int64
}

const healthDeviceCols = `device_id,device_no,secret,old_id,status,health_epoch`

func scanHealthDevice(row *sql.Row) (*healthDevice, error) {
	var d healthDevice
	if err := row.Scan(&d.ID, &d.No, &d.Secret, &d.OldID, &d.Status, &d.HealthEpoch); err != nil {
		return nil, err
	}
	return &d, nil
}

// authenticateHealthDevice supplies an advisory binding, never write authority.
func (h *Handler) authenticateHealthDevice(w http.ResponseWriter, ctx context.Context, req *healthBatchRequest) (*healthDevice, bool) {
	d, err := scanHealthDevice(h.DB.QueryRowContext(ctx, `SELECT `+healthDeviceCols+` FROM device WHERE device_no=?`, req.DeviceNo))
	if errors.Is(err, sql.ErrNoRows) {
		hwFail(w, "DEVICE_AUTH_FAILED", "设备号或密钥不正确")
		return nil, false
	}
	if internalError(w, err) || !checkHealthDeviceCredential(w, req.Secret, d.Secret, d.Status) {
		return nil, false
	}
	return d, true
}

// Health requests never supply battery/appVersion. Avoid transmitting nil
// parameters and evaluating COALESCE for columns whose values stay untouched.
// Two equal timestamp arguments keep positional binding ordered on both engines.
func touchHealthDevice(ctx context.Context, q *sql.Tx, deviceID int64, now time.Time) error {
	_, err := q.ExecContext(ctx, `UPDATE device SET last_time=?,last_online_at=? WHERE device_id=?`, now, now, deviceID)
	return err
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

// The advisory lookup already validated credentials. A nonnil expected owner
// requires full credential and binding revalidation on the authoritative row.
func checkHealthUploadBinding(w http.ResponseWriter, req *healthBatchRequest, d *healthDevice, expected *health.Owner, late bool) bool {
	if d.No != req.DeviceNo {
		message := "设备号或密钥不正确，或设备已停用"
		if late {
			message = "设备号或密钥不正确"
		}
		hwFail(w, "DEVICE_AUTH_FAILED", message)
		return false
	}
	if expected != nil && !checkHealthDeviceCredential(w, req.Secret, d.Secret, d.Status) {
		return false
	}
	if req.BindingVersion < d.HealthEpoch {
		response.Error(w, http.StatusConflict, string(deviceworkflow.EpochExpired), "绑定纪元已过期，请重新登录并清理旧纪元采样")
		return false
	}
	if d.OldID == nil || d.HealthEpoch != req.BindingVersion ||
		(expected != nil && (d.ID != *expected.DeviceID || *d.OldID != expected.OldID)) {
		response.Error(w, http.StatusConflict, string(deviceworkflow.BindingChanged), "绑定已变化，请重新登录；旧绑定数据不能归入新老人")
		return false
	}
	return true
}
