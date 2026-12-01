# Ordinary health transaction tail: existing-row update and start scheduling

**Measurement correction (2026-11-28):** Subsequent parent-event tracing found a multi-second offset between normalized statement and wait timers. The previous statement/file overlap, including apparent zero same-thread file waits, is invalid as attribution and must not guide tuning. The old capture also clipped wait events using statement-clock markers, so file-event distributions represent only the captured subset. Independent elapsed latencies, aggregate counters, and controlled pressure comparisons remain recorded. See [engine wait diagnosis](wsl-engine-waits.md) for identity-based attribution.

2026-11-28. LEADER WSL2 native Linux filesystem accessed through the online Windows Shellway endpoint and PowerShell 7 after the WSL endpoint went offline; original repository at e951f1a. MySQL 8.4.13, Go 1.27.4, GOMAXPROCS=8, 256 MiB buffer pool/redo, O_DIRECT, Doublewrite on, innodb_flush_log_at_trx_commit=1 and sync_binlog=1. Isolated socket-only instance, pristine logical fixture restored independently each arm. No production deployment, schema change, new encoding, index removal, or same-device grouping.

## Candidate: known existing rows

The existing owner-clock lock and authenticated sample lookup prove which primary keys exist. For a batch in which all identity keys were observed, the candidate builds a bounded immutable cached UPDATE statement with a leading VALUES row constructor and STRAIGHT_JOIN to the sample primary key. All mutable fields of the original UPSERT are retained; ownership fields remain unchanged, matching the original duplicate-update semantics. Use existing hex IDs and UNHEX to preserve binary PKs; explicitly cast nullable text payload to JSON. Actual affected rows must equal final distinct accepted updates; failure aborts the transaction. New/mixed identity batches retain UPSERT. No revision, auth, nonce, immutable event or projection semantics change. Test context only, default disabled.

Initial smoke experiment excluded because the context flag was nested under compact-history middleware and not actually applied; add positive branch-execution gate. First real candidate rejected MySQL error 1366: raw binary sample_id in VALUES is converted to character data. Correct with already-owned hex key/UNHEX and explicit JSON cast; rerun plaintext/protected native tests successfully. Tests cover corrected timestamps, Unicode/quote identity, tombstone, multiple intermediate versions, replay, equal-version conflict rollback, mixed new/existing fallback, latest and authenticated history integrity. No change to on-disk key representation.

## Mixed HTTP protocol

Eight device producers offer 40 bursts of three independently signed 64-row revisions, 300 ms between bursts and 2 ms between launches; 960 health and 200 signed SOS per trial plus real profile/login/logout. Same compiled binary within an ABBA; all group flags off, original TEXT history and independent latest ciphertext. Initial and final dirty/pending writes zero. File bytes normalized by actual durable history events. Committed nonce count = successful health + SOS; accepted samples minus duplicates equals history count. Arithmetic mean of two per-arm percentiles, not pooled distributions. File counters are not physical NAND writes.

## Existing-row UPDATE ABBA (A: UPSERT, B: UPDATE for known rows)

| Arm | Health success | SOS success | COMMIT P99 upper ms | SOS P99 ms | Health P99 ms | Events/s | Data B/event | Doublewrite B/event | Redo B/event | Binlog B/event |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| A1 | 844 | 191 | 144.544 | 611.475 | 418.451 | 4242.39 | 2730.46 | 1566.94 | 1799.69 | 913.50 |
| B1 | 933 | 200 | 38.019 | 101.967 | 285.879 | 4818.27 | 2577.56 | 1524.48 | 1825.02 | 913.47 |
| B2 | 948 | 200 | 19.953 | 87.003 | 184.546 | 4908.83 | 2703.93 | 1598.65 | 1850.90 | 913.40 |
| A2 | 954 | 200 | 30.200 | 41.630 | 169.912 | 4951.31 | 2694.98 | 1596.38 | 1864.85 | 913.28 |

Midpoints: COMMIT upper 87.372 -> 28.986 ms (-66.82%), SOS -71.07%, health -20.04%, throughput +5.80%; data -2.65%, Doublewrite -1.27%, redo +0.31%, binlog unchanged. Current sample table -3.08%, history -2.61%. B1/B2 executed 925/940 direct UPDATE statements plus eight first-insert UPSERTs each. A1 severe baseline slowdown (9 client SOS drops), A2 zero; B1/B2 SOS 200 each. UPDATE stage P99 B1/B2 41.065/18.723 ms, UPSERT A1/A2 72.556/21.224 ms. A2 COMMIT upper 30.200 ms, B1 38.019 ms: no stable non-regression established. Keep test-only.

## Logical device concurrency ABBA (A: 8, B: 4)

Only existing admission cap changes. No direct UPDATE or start-permit gate.

| Arm | Health success | SOS success | COMMIT P99 upper ms | SOS P99 ms | Health P99 ms | Events/s | Data B/event | Doublewrite B/event | Redo B/event | Binlog B/event |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| A1 | 928 | 200 | 31.623 | 145.511 | 377.112 | 4840.00 | 2683.86 | 1607.45 | 1863.07 | 913.45 |
| B1 | 912 | 200 | 50.119 | 132.036 | 287.713 | 4708.14 | 2721.68 | 1644.35 | 1864.30 | 913.51 |
| B2 | 925 | 200 | 31.623 | 87.926 | 237.620 | 4758.30 | 2766.46 | 1704.27 | 1864.56 | 913.54 |
| A2 | 946 | 200 | 19.055 | 66.364 | 159.288 | 4933.67 | 2736.17 | 1628.28 | 1872.85 | 913.42 |

Midpoints: COMMIT upper 25.339 -> 40.871 ms (+61.30%), SOS +3.82%, health -2.06%, throughput -3.14%, data +1.26%, Doublewrite +3.49%, redo -0.19%. SOS 200 per arm; health rejections A 46, B 83. Reject shrinking whole-device admission.

## Separate transaction-start permit ABBA

A retains eight logical device slots with no separate start limit. B retains eight logical slots and uses four FIFO permits before pool.Conn and BEGIN. Wait at most 75 ms, cancel on SOS for the same device or context expiry. Dispatch only eligible waiters, not a broadcast; release the permit after COMMIT or rollback/error cleanup. No database connection/row lock while waiting. The existing owner reservation remains local until commit/projection; independent SOS is not held by that logical reservation. Test-only gate, off by default.

| Arm | Health success | SOS success | COMMIT P99 upper ms | SOS P99 ms | Health P99 ms | Events/s | Data B/event | Doublewrite B/event | Redo B/event | Binlog B/event |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| A1 | 958 | 200 | 12.589 | 44.120 | 163.089 | 4931.87 | 2705.64 | 1611.89 | 1886.66 | 913.31 |
| B1 | 911 | 200 | 39.811 | 151.549 | 272.927 | 4670.72 | 2670.16 | 1591.64 | 1851.83 | 913.59 |
| B2 | 931 | 200 | 26.303 | 81.178 | 285.501 | 4830.96 | 2695.56 | 1640.21 | 1839.67 | 913.42 |
| A2 | 820 | 194 | 69.183 | 595.096 | 1237.505 | 4246.14 | 2926.52 | 1788.88 | 1832.07 | 914.08 |

Midpoints: COMMIT upper 40.886 -> 33.057 ms (-19.15%), SOS -63.59%, health -60.13%, throughput +3.53%; data -4.73%, Doublewrite -4.97%, redo -0.73%, binlog -0.02%. A2 had 24 health queue drops and 6 SOS drops, unlike A1 and both B trials. A1 COMMIT 12.589 ms, B1/B2 39.811/26.303 ms. Gate wait P50 0.001 ms in both B, P99 75.028/64.393 ms; health lock P99 A1/B1/B2/A2 74.426/147.674/100.703/300.601 ms. Both B perform worse than the good baseline. Race tests pass for FIFO, SOS cancellation, context cancellation, existing admission and joined waiter completion. Keep disabled: average gain driven in part by unstable A2; no proven stable non-regression.

## Native statement/file overlap diagnosis

Exclusive diagnostic after all 12 untraced ABBA trials. Native wait history 106095/500000, statement history 61087/100000; no ring overflow. Initial two invocation errors excluded (physical accounting explicitly incompatible with native file tracing; MIXED_TX_LIMIT must be unset for the nonphysical diagnostic). Native trace runs with original prepared-statement cache (64) and no scheduling change. 947 successful health uploads (13 rejected), 200/200 SOS, zero duplicate events, 60608 durable health changes, 1147 committed nonces. Do not compare this traced latency against untraced performance.

Prepared statements report statement/com/Execute without SQL_TEXT or DIGEST_TEXT. Preserve production transport rather than disabling statement cache. Raw TSV captures THREAD_ID, EVENT_ID, EVENT_NAME, TIMER_START, TIMER_END, ROWS_AFFECTED for BEGIN, COMMIT, ROLLBACK and all prepared executions affecting >=64 rows, restricted to exact fixture schema and native marker window. Classifier validates 1215 complete transactions and exact COMMIT identity against file trace, 947 two-DML transactions, 939 first executions with 128 affected rows and eight initial 64-row inserts, each followed by 64-row INSERT before COMMIT. It refuses missing/ambiguous pairs, incorrect cardinality or event ordering. These labels are inferred from the known original fixture execution order and exact application stage counts; not direct SQL text. Script classify-prepared-health-pairs.py; raw TSV, original JSONL and classified JSONL retained.

| Native statement | Count | P99 ms | Worst ms | Slowest 1% mean ms | Log-sync union overlap ms | Page write/sync union overlap ms |
|---|---:|---:|---:|---:|---:|---:|
| current_upsert | 947 | 31.970 | 58.214 | 38.402 | 2.877 | 0.000 |
| history_insert | 947 | 21.435 | 59.283 | 37.796 | 0.000 | 0.000 |
| commit | 1215 | 12.075 | 128.913 | 45.892 | 5.688 | 0.000 |

UPSERT slow-tail overlapped other COMMIT intervals 13.566 ms and history INSERT 1.222 ms on average; history INSERT overlapped COMMIT 5.896 ms. Neither had recorded same-thread file waits in the top tail. COMMIT tail same-thread binlog sync averaged 0.362 ms. Native log sync P99 redo 2.268 ms, binlog 5.929 ms; when page I/O was active at log-sync start, redo median 1.356 vs 1.086 ms (295 vs 4488), binlog 4.282 vs 2.912 ms (34 vs 839). Cross-thread overlap is association, not causation; normalized clocks are approximate. Narrow trace excludes reads, mutex/rwlock/condition waits and CPU scheduler delay, so cannot account for the remainder or rule out background I/O. Page overlap zero in these observed extreme statement intervals, not a general no-contention claim. Prior evidence of aggressive flushing regression remains valid.

## Decision

Leave all candidates disabled; reject fixed device cap 4 and do not expand grouping. Next isolate SQL execution engine contention: collect index tree/buffer pool/log mutex and RW-lock/condition waits, per-thread CPU time and runnable delay, then evaluate a smaller pre-BEGIN concurrency/start pacing intervention only if supported by evidence. Preserve full durability and original format. No complete CI, power-loss test, remote push or production deployment.

Raw evidence on LEADER: `~/projects/yihe-commit-tail-evidence-20261128/ordinary-transaction-tail-evidence.tar.gz`, SHA256 `ab2de665c58d5c3f5a4a5a2d07e93173fdd28305380c22fc232b42409b8a5762`.
