# Capability maintenance due-work admission

Baseline: main `7fdfc8a`. The existing capability worker executed an UPDATE whenever any pending or sent command existed, even when all bindings were valid and no deadline was due. It also queried the daily-task list each cycle even if it was empty.

The new capability probe shares the exact transition predicate with the existing atomic UPDATE and adds a dirty-row existence check using the existing `idx_daily_dirty(dirty,updated_at)` index. No migration, polling interval, authorization or state-transition change. The UPDATE still rechecks the predicate against current rows. Work that becomes due after the read-only probe is observed by a subsequent tick (normally two seconds, subject to processing time). No cross-instance in-memory negative cache is used.

## Real MySQL verification

Windows amd64, Go 1.27.4, isolated MySQL 8.4.13 on loopback, innodb_flush_log_at_trx_commit=1, sync_binlog=1, binlog_order_commits=1, log_bin=1. The original regression fixture returned 32 UPDATE statements in 32 ticks with two valid non-due commands. The final candidate returned 0 UPDATE and 32 SELECT statements. The original implementation has two explicit SELECT calls per idle tick, hence 64 SELECT statements by source accounting. This is a reduction from 3 to 1 worker statements per tick in the specific fixture, not a measurement of server disk writes or COMMIT P99. Active cycles incur an additional predicate evaluation inside the existing read probe; large active sets need workload validation.

Actual isolated MySQL integration tests passed:
- TestCapabilitySkipsNotDueCommands (non-due, expiry, retry and real binding change)
- TestCommandMaintenanceAtomicTransitions (atomic rollback, ACK race and fencing)
- TestCapabilityDailyOwnerBatches (owner-separated publication)
- TestCapabilityIdleThenActiveCommands (idle recovery)

Reproduce with a disposable MySQL instance and `TEST_MYSQL_DSN`:
```sh
go test ./internal/handlers -run '^(TestCapabilitySkipsNotDueCommands|TestCommandMaintenanceAtomicTransitions|TestCapabilityDailyOwnerBatches|TestCapabilityIdleThenActiveCommands)$' -count=1 -v
```

Mixed-arrival workload, large command backlog and end-to-end latency require separate acceptance. No whole-system acceleration is claimed.
