# Command maintenance commit reduction and idle security claims

2026-11-28. LEADER WSL2, isolated MySQL 8.4.13, Go 1.27.4; base c4343ed. Production code changes, no schema changes. Full Redo/Binlog durability (1/1), ordered commits, transaction compression OFF. No hardware tuning, artificial commit delay, or change to the SOS path.

## Command maintenance

CapabilityTick's active-command probe remains. A cycle with commands used to issue three independent autocommit UPDATEs for invalid binding cancellation, timeout, and safe retry. Replace with one single-table UPDATE and unchanged predicates. Cancellation has priority over expiry, expiry over retry; only a valid retry clears delivery_token. The single-table SET list updates the token using the old status before setting the new status (MySQL 8.4 UPDATE assignment semantics). All predicates are evaluated inside the statement, using one database statement clock. Terminal states remain unchanged. No read-then-write snapshot outside MySQL and no intentional wait. Existing authorization/binding checks on create, delivery and ACK remain.

Dedicated opt-in benchmark TestCommandMaintenanceCommitAB: real disposable fixture, eight command states, 24 measured maintenance cycles per arm, legacy/candidate/candidate/legacy. Each cycle resets fixture outside timed interval, reads exact Binlog positions, runs only maintenance SQL, then reconciles contiguous event metadata up to the final position and checks every status, attempt count and nullable token. Baseline commits three Xids, candidate one, every cycle. Unchanged follow-up cycle produces zero new Binlog bytes. Actual Xids, not direct measured fsync calls. No SQL row images exported.

| Arm | Cycles | Committed Xids | Binlog bytes | Mean ms | P50 ms | P99 ms |
|---|---:|---:|---:|---:|---:|---:|
| A1 | 24 | 72 | 61584 | 38.471945 | 38.145419 | 46.461309 |
| B1 | 24 | 24 | 43776 | 13.270058 | 13.025879 | 17.809480 |
| B2 | 24 | 24 | 43776 | 12.580271 | 11.045020 | 22.829457 |
| A2 | 24 | 72 | 61584 | 35.899078 | 36.027102 | 46.036359 |

Mean arm latency 37.185512 -> 12.925165 ms (-65.24%); Xids -66.67%, Binlog bytes -28.92%. Small serial maintenance-only workload; per-arm nearest-rank P99 equals max at n=24. This is evidence of actual command-path savings, not a general mixed-load COMMIT P99 claim. One shared statement intentionally provides all-or-nothing maintenance, in contrast to the former three partially committed stages on error.

## Security-audit idle claim

After a successful empty Tick, the worker checks indexed availability without opening an explicit claim transaction. A positive result is only a hint, original SELECT FOR UPDATE SKIP LOCKED/lease update/commit retained. Retry, expired sending lease and external HTTP behavior unchanged. Negative probe skips a cycle; next one-second tick discovers new durable work. Error resets idle state. No audit durability reduction or external I/O inside a transaction.

On a single retained session, 16 empty direct Tick calls increased Com_begin by 16, 16 idle-probe calls by zero. Pending future availability, then due pending and expired sending leases, each delivered successfully with the same idempotency key; cancellation propagates. This reduces explicit read/lock transaction overhead, not durable fsync count. Three existing security alert tests passed (HTTP connection release, retry and lease fencing, redirect prevention).

## Scope

Keep rare storage-tail observation unchanged; no ideal A/A precondition required for this targeted comparison. No claim of million-request error probability. No new natural Group Commit scheduler, daily projection batching, or high-frequency health CPU optimization this round. Production config and transaction durability unchanged. Local commit only; full CI and end-to-end mixed-load performance comparison not run.

All six targeted command integration regressions passed, including injected failure rollback across cancellation/timeout/retry, simultaneous ACK/retry, concurrent delivery claims, stale ACK rejection, binding invalidation, profile replay and profile change rollback/concurrency. Four security-alert integration tests passed.

Raw evidence: `~/projects/yihe-commit-tail-evidence-20261128/command-maintenance-commit-reduction-evidence.tar.gz`, SHA256 `e2a2014139a2e68ffc6cd7b81278f3f8af2290cbb0284c0ece039c9e3de54f8c`.
