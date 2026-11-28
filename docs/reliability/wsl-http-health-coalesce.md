# Opt-in adjacent health upload consolidation at HTTP admission

2026-11-28; LEADER WSL2, MySQL 8.4.13, Go 1.27.4, 256 MiB buffer pool and redo capacity, O_DIRECT, Doublewrite enabled, innodb_flush_log_at_trx_commit=1, sync_binlog=1. Disposable local schemas and fixed synthetic load; no production migration, deploy, remote push or full CI.

## Admission and correctness contract

`YIHE_HEALTH_GROUP=1` (default off), effective only with `YIHE_SOS_PRIORITY=1` and device-first lock order (`HEALTH_LATE_DEVICE_LOCK=0`). The leader owns the existing device and owner slot, selects only the first already-queued same-device request, never waits to fill a group, skips if SOS pending, checks again after locking the device. Two members, <=128 samples combined, <=1 MiB canonical payload, >=50% of the smaller batch identities overlap. Same presented secret and binding epoch; each request independently decoded, validated and HMAC-verified before entering admission, and the authoritative device lock checks that exact credential and binding. A joined waiter cannot separately execute even if its context cancels; precommit rollback requeues it at the original position under the original deadline.

Savepoint before both nonce reservations. If either nonce fails, mixed versions include duplicates, or any conflict/precommit save error occurs, roll back to savepoint and return to original independent processing; if rollback itself fails, abort transaction. Only all-new events take fast path; every accepted version retained, contiguous actual per-member cursor, one current-row write per identity, one latest refresh, one owner clock transition, one device touch. Core projection receives combined immutable batch after commit and before release of owner domain. SOS can proceed immediately after COMMIT; active transaction is not preempted. No auto-reexecution after uncertain commit: both members receive `503 HEALTH_COMMIT_UNKNOWN`, Retry-After 1, with guidance to retry same stable IDs and versions using fresh nonce. No new schema needed. Existing HarmonyOS retries 5xx transiently; Rust simulator distinguishes known admission rejection from ambiguous server response.

## Targeted gates

Original schema: mandatory signatures; actual group metric confirms merged commit; both member cursors, nonce count, history version order, duplicate fallback, conflicting member rollback without losing valid member, replay rejection, invalid signature rejection, fresh-nonce idempotent retry. Final fault gate pauses HTTP response at COMMIT return and independently reads committed rows/nonce; neither member sends success before response release. Actual KILL CONNECTION restricted to transaction in unique fixture schema immediately before COMMIT, both HTTP 503, neither nonce/event persisted, retry succeeds. Simulated lost ACK via replay with fresh nonce after committed group, no additional history. The later wire gate below covers server-committed-but-response-lost; no real power loss. Queue race detector tests passed: pending SOS disables claim and canceled joined peer cannot escape, existing admission tests pass. Existing solo cross-replica nonce and SOS-after-commit projection tests passed.

## HTTP mixed workload

Real loopback HTTP, actual auth middleware, mandatory HMAC for every health/SOS request and fresh nonce. Eight device producers offer 40 bursts of three 64-sample uploads every 300 ms (2 ms between launches), total 960 health and 200 SOS per trial. Two bounded waiting bursts per producer, no unbounded worker queue; closed-loop profile and login/logout workload also present. Version arrival can reorder; account explicitly for duplicate samples and rejected requests. Verify persisted history = accepted samples minus duplicates, and committed nonce count = successful health + SOS; compare normalized full file bytes including final dirty-page drain. Initial/final dirty and pending writes zero; no aggressive flushing during measured traffic. Percentile midpoints are arithmetic means of trial percentiles, not pooled statistics.

## Exploratory packed-slab HTTP ABBA

A feature off, B feature on; both use previous experimental slab and independent latest ciphertext. Race-build compilation overlapped part of B1 (host contention confound); do not use this as final production latency acceptance.

| Arm | Health success | Rejected | SOS success | Groups | Fallbacks | Duplicate samples | COMMIT P99 upper ms | SOS P99 ms | Health P99 ms | Events/s | Data B/event | Doublewrite B/event | Redo B/event | Binlog B/event |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| A1 | 935 | 25 | 200 | 0 | 0 | 192 | 54.954 | 195.973 | 189.917 | 4807.82 | 1944.45 | 1171.78 | 1565.35 | 632.56 |
| B1 | 934 | 26 | 200 | 209 | 0 | 0 | 47.863 | 101.173 | 284.541 | 4875.03 | 1833.39 | 1062.10 | 1290.90 | 561.06 |
| B2 | 949 | 11 | 200 | 241 | 0 | 0 | 23.988 | 74.824 | 162.903 | 4891.75 | 1817.63 | 1058.53 | 1299.14 | 551.42 |
| A2 | 935 | 25 | 200 | 0 | 0 | 0 | 28.840 | 67.484 | 269.345 | 4874.57 | 1965.86 | 1195.94 | 1528.47 | 632.58 |

Midpoints: data -6.63%, Doublewrite -10.44%, Redo -16.28%, Binlog -12.07%, COMMIT upper -14.25%, SOS P99 -33.20%, health P99 -2.57%, throughput +0.87%. All four SOS counts 200; 450 actual grouped commits in B. No queue drops; 50 A,37 B admission rejects. Current sample table B/event -2.79%, history -0.95%. First exploration used packed slab, not default storage.

## Original-schema final ABBA

Final production candidate code, same binary across four trials; original production TEXT history, independent latest, no test DDL or alternate storage mode. No parallel build during measured trials.

| Arm | Health success | Rejected | SOS success | Groups | Fallbacks | Duplicate samples | COMMIT P99 upper ms | SOS P99 ms | Health P99 ms | Events/s | Data B/event | Doublewrite B/event | Redo B/event | Binlog B/event |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| A1 | 946 | 14 | 200 | 0 | 0 | 0 | 25.119 | 174.791 | 182.613 | 4934.85 | 2656.34 | 1548.72 | 1884.72 | 913.34 |
| B1 | 924 | 36 | 199 | 205 | 0 | 0 | 83.176 | 326.008 | 469.092 | 4769.86 | 2588.81 | 1525.75 | 1637.45 | 842.65 |
| B2 | 934 | 26 | 200 | 234 | 0 | 0 | 26.303 | 111.300 | 291.987 | 4771.74 | 2581.65 | 1529.70 | 1597.00 | 833.59 |
| A2 | 952 | 8 | 200 | 0 | 0 | 0 | 12.589 | 64.597 | 176.644 | 4912.42 | 2689.88 | 1589.24 | 1869.13 | 913.44 |

Midpoints: data 2673.11 -> 2585.23 B/event (-3.29%), Doublewrite 1568.98 -> 1527.72 (-2.63%), Redo 1876.93 -> 1617.22 (-13.84%), Binlog 913.39 -> 838.12 (-8.24%). COMMIT 18.854 -> 54.740 ms (+190.33%), SOS 119.694 -> 218.654 ms (+82.68%), health 179.628 -> 380.540 ms (+111.85%), throughput 4923.63 -> 4770.80 (-3.10%). 439 grouped commits, zero fallback during mixed trials; actual conflicts/duplicates/replays exercised separately. Baseline SOS 400/400, group 399/400 (one client queue drop in B1). Both B COMMIT P99 bounds exceed both A; reject production enablement. Current sample table B/event +1.67%, historical table -3.24%. Redo/Binlog savings persist but do not justify latency or emergency-load regression. No physical SSD/NAND attribution.

## True ambiguous commit wire gate

Final independent test uses the actual production MySQL driver via a fixture-only custom dialer. After a real COMMIT command the wrapper reads and verifies server OK, discards the response, closes the connection and returns EOF. Both logical uploads return HTTP 503 HEALTH_COMMIT_UNKNOWN; direct independent DB reads confirm all 12 history events and 15 nonces persisted. Fresh nonce replay of both original versions returns duplicates and leaves history at 12; nonce count becomes 17. The real precommit KILL CONNECTION test and joined waiter cancellation/priority tests also pass. No changes to production network or fault hooks. The final wire test was added after the last benchmark binary; production code unchanged.

## Decision

Keep default OFF. Do not deploy with the old format or claim production-ready performance. Next isolate group lock hold time, signature/nonce SQL, savepoint overhead, history encoding and durable commit; compare dynamic group eligibility using measured lock budget without waiting, and enforce zero SOS loss with fixed arrivals. Use original production format for gating, keep stable payload formats and full durability. No full CI or production deployment.


Raw evidence on LEADER: `~/projects/yihe-commit-tail-evidence-20261128/http-health-coalesce-evidence.tar.gz`, SHA256 `90833e273e7cc4ab9c504191613b6237ff25c499e37e764c9a7f8847fe7466ed`.
