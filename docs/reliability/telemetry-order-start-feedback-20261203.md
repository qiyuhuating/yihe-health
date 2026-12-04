# FIFO inbox index and transaction-start feedback

Local cumulative baseline 2ddff1c (main 7fdfc8a plus prior integration commits). Windows amd64, AMD Ryzen AI 9 H 365, Go 1.27.4, isolated MySQL 8.4.13, innodb_flush_log_at_trx_commit=1, sync_binlog=1, binlog_order_commits=1. No production settings or data changed.

## Queue index

The existing due-time index (status,next_retry_at,id) does not support FIFO by ID. Migration 0052 replaces it with (status,id,next_retry_at), retaining the same index name and count. The read-only head probe uses the covering index, and the locked batch lookup explicitly uses it. The guard, SKIP LOCKED behavior, retry cutoff, savepoints and commit-before-ack contract are unchanged.

A separate synthetic table with the original schema was populated with 100,000 records: 80,000 done and 20,000 pending, 128-byte payloads. The oldest pending record has a future retry time; the other pending rows are due. ANALYZE TABLE before each arm; EXPLAIN ANALYZE on the nonlocking query shapes:

| Query | Baseline rows read at scan node | Candidate rows | Baseline execution node ms | Candidate ms |
|---|---:|---:|---:|---:|
| Head subquery | 20000 (+ separate due probe) | 1 | 4.14 | 0.0591 |
| 32-row batch | 80032 | 32 | 32.1 | 0.0631 |

Old batch used the primary key, old head used the pending index plus sort. New head uses a covering lookup, and batch uses the pending index. One measurement per query; these are plan-node times, not HTTP or locking-read P99. Additional index-write or physical fsync savings are not claimed. The migration rebuild has deployment I/O/metadata-lock costs; schedule during controlled maintenance and use the matching rollback before reverting the schema. Actual fresh migration, blocked head behavior, FIFO replay and cancellation passed. The existing real DB test also executes the actual rollback on populated data and reapplies through MigrateMySQL, verifies both index orders and retained completed rows.

## Transaction-start feedback ABBA

The opt-in experiment enables an initial transaction-start gate of 8 in both arms, then uses the existing mixed COMMIT feedback signal to resize only that gate in B. Atomic limit access and mutex-protected resizing retain in-flight permits, FIFO handoff and SOS cancellation. Zero still disables the gate. No production configuration enables dynamic feedback. 10 repeated focused unit runs passed including resize, cancellation, FIFO and SOS priority.

Each arm uses an isolated migrated schema, 960 fixed arrivals of 64 health samples, 200 SOS, real authentication/profile traffic; GOMAXPROCS=8, 256 MiB redo and buffer pool, 32 KiB binlog cache, SOS priority on, early device lock, no experimental grouping.

| Arm | Feedback | COMMIT P99 upper ms | SOS P99 ms | Health P99 ms | Health OK/rejected | Samples/s |
|---|---|---:|---:|---:|---|---:|
| A1 | off | 18.197 | 22.2564 | 31.7259 | 959/1 | 4929.25 |
| B1 | on | 30.200 | 90.8919 | 138.8478 | 958/2 | 4876.41 |
| B2 | on | 33.113 | 65.9777 | 127.8130 | 960/0 | 4909.14 |
| A2 | off | 23.988 | 45.6910 | 82.1392 | 956/4 | 4904.58 |

Both B arms reduced the budget from 8 to 4, but both exceeded the 50 ms SOS P99 objective and had worse COMMIT and health tails than either A. All 800 SOS persisted and no queue drops occurred. Host IO variation remains substantial; reject this controller for production rather than attributing every regression causally to resizing. No stable physical COMMIT improvement. The opt-in mechanism was later retired from the active branch after confirming it had no production callers. Historical source 67bf079 preserves the experiment and its tests.

Reproduce on historical commit 67bf079 with disposable server and TEST_MYSQL_DSN, RUN_MIXED_SOS_AB=1, MIXED_FIXED_ARRIVALS=1, MIXED_SOS_AUTH=1, MIXED_SOS_WORKERS=8, YIHE_SOS_PRIORITY=1, HEALTH_LATE_DEVICE_LOCK=0, MIXED_START_FEEDBACK=1. Toggle MIXED_COMMIT_FEEDBACK=0/1; run go test ./internal/handlers -run '^TestMixedSOSLatencyAB$' -count=1 -v. Full remote CI, Linux SSSE3, sustained physical write accounting and same-machine Suining comparison remain outstanding.
