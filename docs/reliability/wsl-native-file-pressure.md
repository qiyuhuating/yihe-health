# Native MySQL file event and dirty-page pressure experiments

**Measurement correction (2026-11-28):** Subsequent parent-event tracing found a multi-second offset between normalized statement and wait timers. The previous statement/file overlap, including apparent zero same-thread file waits, is invalid as attribution and must not guide tuning. The old capture also clipped wait events using statement-clock markers, so file-event distributions represent only the captured subset. Independent elapsed latencies, aggregate counters, and controlled pressure comparisons remain recorded. See [engine wait diagnosis](wsl-engine-waits.md) for identity-based attribution.

2026-11-28. Test-only experiment on LEADER WSL2 Linux filesystem, MySQL 8.4.13, Go 1.27.4, GOMAXPROCS=8. Isolated MySQL instance, Unix socket only, O_DIRECT, 256 MiB buffer pool and redo capacity, binlog enabled, `innodb_flush_log_at_trx_commit=1`, `sync_binlog=1`. Eight health devices, two SOS streams, real profile/login mix, fixed arrivals. Default business pool configuration (20 connections; no separate SOS pool configured in this run), SOS priority enabled. No production changes.

## Native trace

Kernel tracing unavailable to the WSL account without privileges. Performance Schema native history avoids ptrace; normalized wait and statement timers are approximate and use different underlying clocks. Only four target file instruments remain enabled in both native trace arms; statement history and wait history long are enabled only in B. Startup history capacity: 500000 waits, 100000 statements. First broad trace rejected because wait history reached capacity; subsequent narrowed traces passed the capacity check. Query/export after workload drain. No SQL text or payloads exported. File waits measure MySQL-observed operations, not physical media completion. Data instrument may include undo files.

| Arm | COMMIT digest P99 upper ms | Samples/s | Health arrival P99 ms | SOS arrival P99 ms | Arrival accounting |
|---|---:|---:|---:|---:|---|
| A1 | 41.687 | 4966.78 | 149.303 | 71.875 | offered=960 completed=956 rejected=3 queue_dropped=1 sos_offered=200 sos_dropped=0 feedback=false |
| B1 | 41.687 | 4889.67 | 445.660 | 215.389 | offered=960 completed=940 rejected=1 queue_dropped=19 sos_offered=200 sos_dropped=0 feedback=false |
| B2 | 25.119 | 4844.82 | 392.542 | 422.411 | offered=960 completed=946 rejected=1 queue_dropped=13 sos_offered=200 sos_dropped=2 feedback=false |
| A2 | 14.454 | 4910.90 | 110.825 | 118.731 | offered=960 completed=959 rejected=1 queue_dropped=0 sos_offered=200 sos_dropped=0 feedback=false |

Two-trial midpoints (not pooled percentiles): COMMIT upper bound 28.071 -> 33.403 ms (+19.0%), throughput -1.45%. End-to-end tails and drops worsen in the observed B trials; host variation and background state prevent attributing every difference to instrumentation. Not a zero-overhead trace.

| Trace | File | Page inactive at log sync start: P50 ms (n) | Page active at log sync start: P50 ms (n) |
|---|---|---:|---:|
| B1 | redo.sync | 2.213 (2494) | 5.757 (236) |
| B1 | binlog.sync | 5.951 (995) | 8.276 (76) |
| B2 | redo.sync | 1.061 (5349) | 2.084 (292) |
| B2 | binlog.sync | 2.645 (1194) | 6.489 (44) |

## Controlled dirty-page pressure ABBA

Before each trial, temporarily set dirty-page thresholds to zero, wait for <=64 dirty pages, then set max dirty pages to 90% (A) or 1% (B); low-water mark zero in both arms. Initial measured dirty pages 0/0/0/1. All four arms use identical native tracing, no feedback controller, same durability settings. Restore original thresholds in test cleanup. Separate schema per trial; no claim of identical full database/host state. This is a causal challenge, not a tuning recommendation.

| Arm | Exact native COMMIT P99 ms | Digest P99 upper ms | Data writes MB | Doublewrite MB | Data sync count | Redo sync P99 ms | Binlog sync P99 ms | SOS arrival P99 ms |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| A1 | 11.618 | 12.023 | 133.775 | 71.139 | 328 | 2.197 | 5.046 | 30.797 |
| B1 | 37.939 | 38.019 | 189.940 | 127.304 | 505 | 6.044 | 14.324 | 396.186 |
| B2 | 32.432 | 33.113 | 188.563 | 125.944 | 491 | 6.557 | 13.314 | 349.240 |
| A2 | 13.642 | 13.804 | 132.432 | 69.796 | 322 | 2.350 | 5.783 | 45.758 |

| Arm | Samples/s | Health arrival P99 ms | Arrival accounting | Native COMMIT records | Digest count |
|---|---:|---:|---|---:|---:|
| A1 | 4938.62 | 120.897 | offered=960 completed=958 rejected=2 queue_dropped=0 sos_offered=200 sos_dropped=0 feedback=false | 1228 | 1228 |
| B1 | 4873.47 | 340.377 | offered=960 completed=947 rejected=4 queue_dropped=9 sos_offered=200 sos_dropped=1 feedback=false | 1210 | 1207 |
| B2 | 4904.68 | 392.022 | offered=960 completed=946 rejected=3 queue_dropped=11 sos_offered=200 sos_dropped=1 feedback=false | 1209 | 1206 |
| A2 | 4908.94 | 165.102 | offered=960 completed=959 rejected=0 queue_dropped=1 sos_offered=200 sos_dropped=0 feedback=false | 1229 | 1229 |

Midpoints: exact COMMIT P99 12.630 -> 35.186 ms (+178.6%); data writes +42.2%; Doublewrite writes +79.7%; data sync count +53.2%; Redo sync P99 +177.1%; Binlog sync P99 +155.2%; throughput -0.7%. Both B trials exceed both A trials in COMMIT P99, data write bytes and Doublewrite bytes; SOS client drops 0 in A, 1 in each B. All admitted successes matched persisted history and incident counts. Explicit COMMIT statement history counts differ slightly from digest snapshots; use exact native distributions separately. Doublewrite write events observed, no independent sync event in these traces.

## Decision

Reject aggressive page flushing for this workload. The intervention strengthens evidence for interference between page flushing and transaction log persistence, but does not establish physical SSD queue attribution. A second application WAL would create a new durability/authorization boundary; do not acknowledge outside MySQL. Next candidate: decrease durable bytes through authenticated compact binary health history envelopes (currently base64 text), with explicit migration and rotation/reader compatibility validation; compare actual redo/data/doublewrite bytes and fixed-arrival tails. Do not reduce durability or disable Doublewrite. No production performance gain established.

## Reproduce

Use an exclusive disposable MySQL server, not a production instance. Run `TestMixedSOSLatencyAB` with `RUN_MIXED_SOS_AB=1 MIXED_SOS_AUTH=1 MIXED_FIXED_ARRIVALS=1 MIXED_TRACE_PHASES=1 MIXED_TRACE_SYNC=1 MIXED_SOS_WORKERS=8 YIHE_SOS_PRIORITY=1 MIXED_PS_FILE_MODE=1`. Set `TEST_MYSQL_DSN` to disposable server. For trace arms set `MIXED_PS_FILE_TRACE` to a new file; unset for control. For pressure arms set `MIXED_FLUSH_PRESSURE=baseline` or `eager` and enable trace in both. Configure history capacities at startup. Analyze via `python3 scripts/reliability/analyze-ps-file-trace.py path.jsonl`. The test changes global instrumentation only when explicitly opted in; shut down disposable instance after experiments.

Raw synthetic fixture evidence retained locally on LEADER in `~/projects/yihe-commit-tail-evidence-20261128/raw-native-and-pressure.tar.gz`; SHA256 `fbff7437f2c15ef90b1d313d70e73b09ec23e31b7036a6dd657187ca05a43274`.
