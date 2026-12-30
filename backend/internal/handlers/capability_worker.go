package handlers

import (
	"context"
	"database/sql"
	"log"
	"strings"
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
// Cancellation wins over expiry, expiry over retry, with one maintenance-tick clock.
const commandBindingQuery = `EXISTS(SELECT 1 FROM device d
 WHERE d.device_id=device_command.device_id AND d.old_id=device_command.old_id
 AND d.health_epoch=device_command.epoch AND d.status<>0`
const commandBindingValid = commandBindingQuery + ")"
const commandExpired = `(expires_at<=CURRENT_TIMESTAMP(6) OR
 (status='sent' AND retry_at<=CURRENT_TIMESTAMP(6) AND attempts>=max_attempts))`
const commandRetryDue = `(status='sent' AND retry_at<=CURRENT_TIMESTAMP(6)
 AND expires_at>CURRENT_TIMESTAMP(6) AND attempts<max_attempts)`

// Share the transition predicate between the non-locking probe and UPDATE.
const commandMaintenanceDue = `status IN ('pending','sent') AND
 (NOT ` + commandBindingValid + ` OR ` + commandExpired + ` OR ` + commandRetryDue + `)`

const maintainDeviceCommandsSQL = `UPDATE device_command FORCE INDEX(PRIMARY) SET
 delivery_token=CASE WHEN ` + commandRetryDue + ` AND ` + commandBindingValid + ` THEN NULL ELSE delivery_token END,
 status=CASE WHEN NOT ` + commandBindingValid + ` THEN 'cancelled'
 WHEN ` + commandExpired + ` THEN 'timeout' ELSE 'pending' END
 WHERE ` + commandMaintenanceDue

// The update must use a current, locking read of the device, not a repeatable
// read snapshot from before an ACK or rebind. The device keys are prelocked
// below, so this read cannot invert the device/command lock order.
var maintainDeviceCommandsAtSQL = strings.ReplaceAll(
	strings.ReplaceAll(maintainDeviceCommandsSQL, commandBindingValid, commandBindingQuery+" FOR SHARE)"),
	"CURRENT_TIMESTAMP(6)", "?")

// The initial probe selects candidates without locking command index records.
// ACK, pull, and profile updates lock the device before touching commands.
// Lock the same device records in ascending order before any command write,
// otherwise a status-index scan can deadlock with an ACK holding the primary
// command record. Lock missing device keys as well (orphan cancellation).
// Revalidate every transition under these locks and keep the complete tick
// atomic, even when a bounded SQL parameter batch is needed.
func (h *Handler) maintainDeviceCommands(ctx context.Context) error {
	var cutoff time.Time
	var devices, commands []any
	var previous int64
	err := db.QueryEach(ctx, h.DB, func(rows *sql.Rows) error {
		var deviceID, commandID int64
		if err := rows.Scan(&deviceID, &commandID, &cutoff); err != nil {
			return err
		}
		if len(devices) == 0 || previous != deviceID {
			devices = append(devices, deviceID)
			previous = deviceID
		}
		commands = append(commands, commandID)
		return nil
	}, "SELECT device_id,id,CURRENT_TIMESTAMP(6) FROM device_command WHERE "+commandMaintenanceDue+" ORDER BY device_id,id")
	if err != nil {
		return err
	}
	if len(commands) == 0 {
		return nil
	}

	// Selection is outside the transaction: a repeatable-read snapshot
	// established before waiting on a rebind could otherwise see its old
	// epoch even after the device record lock has been acquired.
	tx, err := h.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// All candidates are locked before any UPDATE. A newly due command is
	// eligible on the next tick; no unlocked device is updated by this tick.
	const batchSize = 256
	for start := 0; start < len(devices); start += batchSize {
		batch := devices[start:min(start+batchSize, len(devices))]
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(batch)), ",")
		err = db.QueryEach(ctx, tx, func(rows *sql.Rows) error {
			var id int64
			return rows.Scan(&id)
		}, "SELECT device_id FROM device FORCE INDEX(PRIMARY) WHERE device_id IN ("+placeholders+") ORDER BY device_id FOR UPDATE", batch...)
		if err != nil {
			return err
		}
	}
	// A single database clock for every batch; no conditional transition
	// can observe a different deadline solely because its device sorts later.
	clockArgs := make([]any, strings.Count(maintainDeviceCommandsAtSQL, "?"))
	for i := range clockArgs {
		clockArgs[i] = cutoff
	}
	for start := 0; start < len(commands); start += batchSize {
		batch := commands[start:min(start+batchSize, len(commands))]
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(batch)), ",")
		_, err = tx.ExecContext(ctx, maintainDeviceCommandsAtSQL+" AND id IN ("+placeholders+")", append(clockArgs, batch...)...)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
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
