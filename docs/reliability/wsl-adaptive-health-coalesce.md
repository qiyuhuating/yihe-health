# Adaptive health upload grouping with measured device-lock cost

2026-11-28. LEADER native WSL2, MySQL 8.4.13, Go 1.27.4, 256 MiB buffer pool/redo, O_DIRECT, Doublewrite on, both durability settings 1. Original production TEXT history and independent latest ciphertext, no experimental encoding/index flags, no production migration. Disposable local schemas.

## Storage transaction changes

The owner clock is held before version selection. `SaveProtectedGroup` evaluates all-new versions and conflicts before calling the admission callback, allocating revisions, or writing current/history rows. The callback checks priority/budget and reserves two independently signed nonces using one atomic InnoDB multi-row INSERT, not INSERT IGNORE. Equal nonce digests are rejected before DML; MySQL duplicate key rolls back the complete statement. The old SAVEPOINT and RELEASE, and one of two nonce round trips, are removed. If selection rejects or the atomic statement reports a duplicate, the leader can use its original single-request path. Other errors abort the transaction, no automatic re-execution after commit-unknown. Same binding/secret verified with the device row locked, device-first lock order preserved. All intermediate revisions retained. No new schema required.

## Device lock budget

Group off by default. `YIHE_HEALTH_GROUP=1` with SOS priority and device-first lock order enables the candidate; final version defaults to adaptive control (explicit `YIHE_HEALTH_GROUP_ADAPTIVE=0` only for static correctness fixtures; do not deploy static). Controller retains 16 solo/group timing observations, eight solo observations before a probe, P75 conservative prediction from held lock time plus measured history encoding and INSERT scaled by canonical row and payload work units. 25 ms hold, 12 ms COMMIT thresholds, 150 ms cooldown on an observed exceedance, at most one in-flight group per process. No group formation wait. In final version, after 2 seconds stale observations are invalid, requiring fresh solo samples. Before selection and after actual owner-lock/sample lookup, reevaluate elapsed device-lock time plus predicted remaining work, subtract measured preflight already done. Any pending SOS blocks the claim and both prewrite rechecks. Once group DML starts, transaction is not preempted. These are predictive admission budgets, not hard execution deadlines or a guarantee that I/O completes within 25 ms. Group overlap preparation outside the shared admission mutex. On COMMIT success, release SOS admission before diagnostic callbacks or projection publication; owner reservation retained through publication. Precise timestamps taken at physical device lock acquisition/COMMIT return.

## Instrumentation

Fixed trace stages: owner lock, sample lookup, version selection, nonce (single/group), revision reserve/refill, current upsert, history encoding/INSERT, latest refresh, device touch, COMMIT, group/single lock hold. No SQL contents or credential labels. Normal disabled path has no timing clock read unless request trace supplied. History encode/INSERT are separately observed; their sum is used in budget.

## Experimental protocol

Real loopback HTTP and actual auth/CSRF/access middleware. Eight devices offer 40 bursts of three independently signed 64-sample uploads every 300 ms (2 ms launch spacing), 960 health requests and 200 signed SOS per arm, real profile/login/logout load. Count accepted samples minus duplicates, durable history, nonce count = successful health + SOS. Account all rejections/queue drops; full data file bytes include end drain, normalized by persisted events. Same binary within each ABBA. No parallel builds during traffic. COMMIT P99 is histogram bucket upper bound; report arithmetic mean of per-run percentiles, not pooled. File bytes not SSD/NAND bytes.

## First adaptive ABBA (before elapsed-budget recheck)

| Arm | Groups | Budget denies | Health success | SOS success | COMMIT P99 upper ms | SOS P99 ms | Health P99 ms | Events/s | Data B/event | Doublewrite B/event | Redo B/event | Binlog B/event |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| A1 | 0 | 0 | 941 | 200 | 21.878 | 182.722 | 210.022 | 4879.20 | 2600.54 | 1556.68 | 1873.28 | 913.39 |
| B1 | 149 | 105 | 955 | 200 | 20.893 | 31.531 | 189.827 | 4955.98 | 2563.75 | 1466.57 | 1688.00 | 863.33 |
| B2 | 0 | 210 | 919 | 200 | 57.544 | 254.162 | 287.369 | 4751.45 | 2684.65 | 1614.64 | 1859.41 | 913.46 |
| A2 | 0 | 0 | 839 | 198 | 158.489 | 394.836 | 428.762 | 4310.58 | 2722.21 | 1628.87 | 1846.92 | 913.74 |

Midpoints: COMMIT upper 90.183 -> 39.218 ms (-56.51%), SOS 288.779 -> 142.847 ms (-50.53%), health 319.392 -> 238.598 ms (-25.30%), events/s 4594.89 -> 4853.71 (+5.63%); data -1.40%, Doublewrite -3.28%, Redo -4.64%, Binlog -2.76%. A2 is an outlier with two client SOS drops, B2 zero groups due to controller pressure. B1 group lock P99 21.913 ms, B2 not measurable. Cannot attribute pooled average improvement to grouping: substantial baseline variability and unequal group exposure. First-arm phase diagnosis: A1 history encode P99 0.794 ms, history INSERT 14.357 ms, current UPSERT 19.841 ms, COMMIT 20.092 ms, device lock hold 100.910 ms. B1 atomic two-nonce INSERT P50 0.283 ms (149 groups), individual nonce P50 0.276 ms, group lock P50/P95/P99 13.676/18.127/21.913 ms. The costly tail is SQL/commit rather than ciphertext generation.

## Final ABBA (elapsed-lock recheck and expired estimates)

| Arm | Groups | Budget denies | Fallbacks | Health success | SOS success | COMMIT P99 upper ms | SOS P99 ms | Health P99 ms | Events/s | Data B/event | Doublewrite B/event | Redo B/event | Binlog B/event |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| A1 | 0 | 0 | 0 | 950 | 200 | 22.909 | 59.981 | 181.708 | 4904.67 | 2614.97 | 1512.02 | 1845.42 | 913.39 |
| B1 | 1 | 241 | 0 | 937 | 200 | 30.200 | 73.917 | 285.088 | 4861.38 | 2621.47 | 1573.16 | 1858.29 | 913.09 |
| B2 | 113 | 133 | 5 | 935 | 200 | 26.303 | 89.515 | 285.057 | 4838.79 | 2563.83 | 1513.55 | 1716.47 | 874.72 |
| A2 | 0 | 0 | 0 | 953 | 200 | 11.482 | 33.901 | 199.212 | 4868.20 | 2711.24 | 1611.75 | 1856.60 | 913.50 |

Midpoints: data 2663.10 -> 2592.65 B/event (-2.65%), Doublewrite 1561.88 -> 1543.35 (-1.19%), Redo 1851.01 -> 1787.38 (-3.44%), Binlog 913.44 -> 893.90 (-2.14%); COMMIT upper 17.195 -> 28.251 ms (+64.30%), SOS P99 46.941 -> 81.716 (+74.08%), health P99 190.460 -> 285.072 (+49.68%), throughput 4886.44 -> 4850.09 (-0.74%). All four SOS counts 200, no queue drops, 114 grouped commits, 374 initial budget declines, 5 semantic/priority fallbacks and no measured budget recheck declines. 17 A and 48 B health admission rejections. Both B commit P99 upper bounds exceed both A. Group lock P99 B1 15.150 ms (one observation, not statistically meaningful), B2 18.664 ms (113 groups); B2 group lock P95/P99 measured, ordinary lock P99 B1/B2 149.693/133.059 ms. This is not a stable performance win; group exposures differ, and baseline host/IO variability remains. Do not enable production.

## Correctness gates

Race detector passed the measured budget, canceled joined waiter and baseline admission tests. Real original-schema MySQL signed HTTP tests passed: independent nonce/response and all historical revisions, existing second-row nonce collision rolls back the atomic INSERT and leaves valid first nonce usable, version conflicts and duplicate retry, precommit connection termination, actual wire-level COMMIT OK discarded after server commit, fresh-nonce idempotent retry. Final signed SOS injected after group version selection and before any group nonce/sample DML: the group is declined, SOS and both original health requests eventually persist, no grouped commit. Solo cross-replica replay and SOS-after-commit-before-projection gates also passed. The final late-SOS test was added after the final ABBA binary; production code unchanged.

## Decision

Keep group feature default OFF. Zero SOS drops and observed group P99 below budget, but COMMIT P99 non-regression fails. Do not weaken durability, enlarge group limit or loosen budget merely to inflate hit rate. Next isolate the remaining ordinary transaction tail: current UPSERT, history INSERT and COMMIT under synchronized arrival bursts; attribute actual wait stages and file IO to concurrent workers, then evaluate the smallest scheduling or lock-hold reduction with no group as the baseline. No production deployment, schema migration, power-cut test, full CI or remote push.


Raw evidence on LEADER: `~/projects/yihe-commit-tail-evidence-20261128/adaptive-health-coalesce-evidence.tar.gz`, SHA256 `1649aaa0e3eb5ee920e63e8294e7fc48e3bd3a8c67161bc10f678833dcb063ce`.
