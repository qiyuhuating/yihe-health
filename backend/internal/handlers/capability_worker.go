package handlers

import (
	"context"
	"log"
	"time"

	"yihe-care/internal/db"
	"yihe-care/internal/health"
	"yihe-care/internal/observability"
)

// CapabilityTick performs no external I/O and is safe with concurrent instances.
func (h *Handler) CapabilityTick(ctx context.Context) error {
	var carePending, messagesPending, rulesActive int64
	var commandsActive bool
	if err := h.DB.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM care_notification_outbox WHERE status IN ('pending','failed','sending') AND exhausted=false),
 (SELECT count(*) FROM message_outbox WHERE status IN ('pending','failed','sending')),(SELECT count(*) FROM rule_state WHERE active=true),
 EXISTS(SELECT 1 FROM device_command WHERE status IN ('pending','sent'))`).Scan(&carePending, &messagesPending, &rulesActive, &commandsActive); err != nil {
		return err
	}
	observability.Default.Set(`yihe_outbox_backlog{queue="care"}`, float64(carePending))
	observability.Default.Set(`yihe_outbox_backlog{queue="message"}`, float64(messagesPending))
	observability.Default.Set("yihe_rules_active", float64(rulesActive))
	observability.Default.Set("yihe_capability_heartbeat_timestamp_seconds", float64(time.Now().Unix()))
	// A negative probe only skips an empty maintenance cycle. Concurrent
	// inserts are observed on the next two-second tick; every actual
	// transition still uses the original binding and expiry predicates.
	if commandsActive {
		if err := h.maintainDeviceCommands(ctx); err != nil {
			return err
		}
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

// Single-table UPDATE: MySQL evaluates assignments left to right. Clear the
// token against the original sent state, then change status. All predicates
// are evaluated by the database, not against an unlocked Go-side snapshot.
// Cancellation wins over expiry, expiry over retry, with one statement clock.
const commandBindingValid = `EXISTS(SELECT 1 FROM device d
 WHERE d.device_id=device_command.device_id AND d.old_id=device_command.old_id
 AND d.health_epoch=device_command.epoch AND d.status<>0)`
const commandExpired = `(expires_at<=CURRENT_TIMESTAMP(6) OR
 (status='sent' AND retry_at<=CURRENT_TIMESTAMP(6) AND attempts>=max_attempts))`
const commandRetryDue = `(status='sent' AND retry_at<=CURRENT_TIMESTAMP(6)
 AND expires_at>CURRENT_TIMESTAMP(6) AND attempts<max_attempts)`

const maintainDeviceCommandsSQL = `UPDATE device_command SET
 delivery_token=CASE WHEN ` + commandRetryDue + ` AND ` + commandBindingValid + ` THEN NULL ELSE delivery_token END,
 status=CASE WHEN NOT ` + commandBindingValid + ` THEN 'cancelled'
 WHEN ` + commandExpired + ` THEN 'timeout' ELSE 'pending' END
 WHERE status IN ('pending','sent') AND
 (NOT ` + commandBindingValid + ` OR ` + commandExpired + ` OR ` + commandRetryDue + `)`

func (h *Handler) maintainDeviceCommands(ctx context.Context) error {
	_, err := h.DB.ExecContext(ctx, maintainDeviceCommandsSQL)
	return err
}

func (h *Handler) RunCapabilities(ctx context.Context) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		attempt, cancel := context.WithTimeout(ctx, 20*time.Second)
		err := h.CapabilityTick(attempt)
		cancel()
		if err != nil && ctx.Err() == nil {
			log.Print("device capability maintenance failed; retrying")
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
