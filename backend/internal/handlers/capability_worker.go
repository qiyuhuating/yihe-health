package handlers

import (
	"context"
	"database/sql"
	"log"
	"time"

	"yihe-care/internal/db"
	"yihe-care/internal/health"
	"yihe-care/internal/observability"
)

// CapabilityTick performs no external I/O and is safe with concurrent instances.
func (h *Handler) CapabilityTick(ctx context.Context) error {
	var carePending, messagesPending, rulesActive int64
	var commandsDue, dailyDirty bool
	if err := h.DB.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM care_notification_outbox WHERE status IN ('pending','failed','sending') AND exhausted=false),
 (SELECT count(*) FROM message_outbox WHERE status IN ('pending','failed','sending')),(SELECT count(*) FROM rule_state WHERE active=true),
 EXISTS(SELECT 1 FROM device_command WHERE `+commandMaintenanceDue+`),
 EXISTS(SELECT 1 FROM metric_daily WHERE dirty=true)`).Scan(&carePending, &messagesPending, &rulesActive, &commandsDue, &dailyDirty); err != nil {
		return err
	}
	observability.Default.Set(`yihe_outbox_backlog{queue="care"}`, float64(carePending))
	observability.Default.Set(`yihe_outbox_backlog{queue="message"}`, float64(messagesPending))
	observability.Default.Set("yihe_rules_active", float64(rulesActive))

	// Skip UPDATE when no command can transition. Due times or binding
	// changes after the probe are observed on the next tick; UPDATE still
	// revalidates the complete predicate against current rows.
	if commandsDue {
		if err := h.maintainDeviceCommands(ctx); err != nil {
			return err
		}
	}
	if dailyDirty {
		if err := h.refreshDirtyDaily(ctx); err != nil {
			return err
		}
	}
	observability.Default.Set("yihe_capability_heartbeat_timestamp_seconds", float64(time.Now().Unix()))
	return nil
}

func (h *Handler) refreshDirtyDaily(ctx context.Context) error {
	type dailyTask struct {
		id    string
		owner int64
	}
	tasks, err := db.QueryList(ctx, h.DB, func(rows *sql.Rows) (dailyTask, error) {
		var task dailyTask
		err := rows.Scan(&task.id, &task.owner)
		return task, err
	}, "SELECT cache_key,old_id FROM metric_daily WHERE dirty=true ORDER BY updated_at,cache_key LIMIT 16")
	if err != nil {
		return err
	}
	// Preserve oldest-owner-first selection, without mixing owners in a
	// publication transaction or waiting to accumulate a larger batch.
	groups := make(map[int64][]string)
	var owners []int64
	for _, task := range tasks {
		if len(groups[task.owner]) == 0 {
			owners = append(owners, task.owner)
		}
		groups[task.owner] = append(groups[task.owner], task.id)
	}
	for _, owner := range owners {
		ids := groups[owner]
		for len(ids) > 0 {
			n := min(len(ids), health.DailyRefreshBatchLimit)
			if err = health.RefreshDailyBatch(ctx, h.DB, owner, ids[:n], h.Box); err != nil {
				return err
			}
			ids = ids[n:]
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

// Share the transition predicate between the non-locking probe and UPDATE.
const commandMaintenanceDue = `status IN ('pending','sent') AND
 (NOT ` + commandBindingValid + ` OR ` + commandExpired + ` OR ` + commandRetryDue + `)`

const maintainDeviceCommandsSQL = `UPDATE device_command SET
 delivery_token=CASE WHEN ` + commandRetryDue + ` AND ` + commandBindingValid + ` THEN NULL ELSE delivery_token END,
 status=CASE WHEN NOT ` + commandBindingValid + ` THEN 'cancelled'
 WHEN ` + commandExpired + ` THEN 'timeout' ELSE 'pending' END
 WHERE ` + commandMaintenanceDue

func (h *Handler) maintainDeviceCommands(ctx context.Context) error {
	_, err := h.DB.ExecContext(ctx, maintainDeviceCommandsSQL)
	return err
}

func (h *Handler) RunCapabilities(ctx context.Context) {
	observability.Default.Set("yihe_capability_heartbeat_timestamp_seconds", 0)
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
