# Storage allocation and Binlog transaction cache experiments

2026-11-28, LEADER WSL2 through PowerShell 7/Shellway; base d344cc1. Reused the previously retained socket-only disposable MySQL 8.4.13 server. Go 1.27.4, GOMAXPROCS=8, original TEXT history, original independent latest payload, eight logical health workers, no request grouping, no experimental UPDATE or transaction-start gate. 256 MiB buffer pool and redo, O_DIRECT, Doublewrite enabled, innodb_flush_log_at_trx_commit=1, sync_binlog=1, binlog_order_commits=1. No Group Commit artificial delay or threshold. Every trial restores the same logical fixture and validates persisted history and nonce accounting. Eight devices offer 960 independently signed 64-row revisions, 200 SOS, and real login/profile load. Full physical accounting includes deferred dirty-page drain. Means of per-arm percentiles, not pooled percentiles.

## Intervention

MySQL 8.4 Linux allocation can reserve space through posix_fallocate rather than explicitly zero-writing new pages; the redo allocation recovery record is retained. The MySQL manual recommends increasing AUTOEXTEND_SIZE to avoid fragmentation with small allocations. Test A uses default initialization and extent sizing; allocation B turns innodb_extend_and_initialize OFF and sets health_sample AUTOEXTEND_SIZE=8M and health_change AUTOEXTEND_SIZE=16M. This does not pre-grow a file outside transactions and does not prove fsync is absent. https://dev.mysql.com/doc/refman/8.4/en/innodb-optimize-tablespace-page-allocation.html

The baseline global binlog_cache_size=32768 caused disk overflow on essentially every successful 64-sample health transaction. Test cache B sets 131072 before fixture creation so new connections get the changed value. Theoretical extra cache upper bound for 64 connections is 6 MiB; not measured RSS. Cache disk-use status is the primary spill metric. Binlog COUNT_MISC is not exact fsync count. Early ABBA cache file instrumentation was disabled; zero cache-file write counters there are unavailable, not zero IO. Final harness explicitly logs whether the instrument is enabled. https://dev.mysql.com/doc/refman/8.4/en/replication-options-binary-log.html

Combined B uses both changes. All changes applied exclusively to the isolated server and reset afterwards; no schema changes committed for production. Allocation and combined B finish with larger history file reservations. P_S write bytes are counted file operations, not block/NAND writes.

## Twelve untraced trials

| Experiment | Arm | Health success | SOS success | UPSERT P99 ms | History INSERT P99 ms | Lock hold P99 ms | COMMIT P99 upper ms | SOS P99 ms | Health P99 ms | Events/s | Data B/event | Cache spills/use |
|---|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| allocate | A1 | 947 | 200 | 24.572 | 16.017 | 113.497 | 38.019 | 103.803 | 186.281 | 4857.31 | 2550.00 | 947/1283 |
| allocate | B1 | 956 | 200 | 4.066 | 1.755 | 22.429 | 10.965 | 24.198 | 57.085 | 4982.73 | 1550.73 | 956/1292 |
| allocate | B2 | 950 | 200 | 5.317 | 1.609 | 41.036 | 28.840 | 87.832 | 126.940 | 4955.40 | 1588.28 | 950/1278 |
| allocate | A2 | 933 | 200 | 54.263 | 37.697 | 143.717 | 27.542 | 212.965 | 362.042 | 4797.68 | 2687.31 | 933/1261 |
| cache | A1 | 927 | 200 | 51.630 | 46.963 | 157.050 | 38.019 | 169.914 | 264.519 | 4734.71 | 2724.04 | 927/1255 |
| cache | B1 | 930 | 200 | 56.713 | 40.997 | 137.957 | 26.303 | 97.824 | 267.755 | 4829.58 | 2755.17 | 0/1258 |
| cache | B2 | 957 | 200 | 25.257 | 13.061 | 71.572 | 13.183 | 43.678 | 167.753 | 4957.11 | 2730.13 | 0/1293 |
| cache | A2 | 953 | 200 | 25.735 | 12.298 | 60.787 | 11.482 | 28.822 | 169.140 | 4871.26 | 2744.28 | 953/1293 |
| combined | A1 | 946 | 200 | 25.885 | 19.825 | 73.745 | 31.623 | 162.628 | 185.067 | 4885.43 | 2678.53 | 946/1278 |
| combined | B1 | 957 | 200 | 8.847 | 1.815 | 40.225 | 27.542 | 59.980 | 105.145 | 4921.60 | 1607.16 | 0/1285 |
| combined | B2 | 957 | 200 | 8.577 | 6.725 | 61.353 | 39.811 | 61.152 | 139.108 | 4976.88 | 1599.67 | 0/1277 |
| combined | A2 | 919 | 200 | 73.882 | 48.011 | 159.505 | 43.652 | 161.444 | 390.212 | 4799.56 | 2715.72 | 919/1243 |

| Comparison | UPSERT P99 | History INSERT P99 | Lock hold P99 | COMMIT P99 | SOS P99 | Health P99 | Throughput | Data bytes/event |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| allocate | -88.10% | -93.74% | -75.33% | -39.29% | -64.63% | -66.44% | +2.93% | -40.06% |
| cache | +5.95% | -8.78% | -3.81% | -20.23% | -28.80% | +0.43% | +1.88% | +0.31% |
| combined | -82.54% | -87.41% | -56.45% | -10.52% | -62.62% | -57.54% | +2.20% | -40.55% |

Allocation: data file write bytes/event -40.07%, history P99 -93.74%, device-lock P99 -75.33%; candidate COMMIT 10.965/28.840 ms versus baseline 38.019/27.542. Cache: 1880/2548 spills in A versus 0/2551 in B. Cache candidate COMMIT 26.303/13.183 versus A 38.019/11.482. Combined: 1865/2521 spills in A versus 0/2562 in B; 55 -> 6 health admission rejections, no SOS drops in any of 12 arms; candidate COMMIT 27.542/39.811 versus A 31.623/43.652. Both combined B have substantially lower DML and SOS P99 than both A. All comparisons have some COMMIT tail overlap and no strict per-arm non-regression guarantee. Candidate history files 64 MiB vs A 52-56 MiB; sample files 8 MiB in all arms. No direct production enable.

## Native mechanism validation

The first native attempt was rejected because Binlog rotated in the measured interval. Both final native runs pass after rotation before fixture setup. Baseline: 900 health requests succeeded, one duplicate 64-row request, 57536 durable events; combined: 952 successes, 60928 durable events; SOS 200/200 in both. Wait/statement histories remain below ring capacity. Native traces are diagnostic only, separate from the untraced ABBA.

| Parent statement / wait | Baseline | Combined |
|---|---:|---:|
| health_sample.ibd.sync, count | 38 | 1 |
| health_sample.ibd.sync, total ms | 394.839 | 4.870 |
| health_change.ibd.sync, count | 69 | 4 |
| health_change.ibd.sync, total ms | 556.784 | 25.433 |
| COMMIT-parent Binlog sync count | 961 | 1127 |
| COMMIT-parent Binlog sync total ms | 8544.412 | 7277.722 |
| COMMIT-parent Binlog sync mean per sync ms | 8.891 | 6.458 |
| COND_done, health-associated thread cumulative ms | 5481.467 | 1467.900 |
| LOCK_log, health-associated thread cumulative ms | 2178.369 | 998.569 |
| LOCK_sync, health-associated thread cumulative ms | 2588.322 | 1500.177 |

Direct parent DML file writes in baseline: 7,847,936 bytes health_sample and 54,394,880 bytes health_change; no corresponding direct writes observed in combined (fallocate is not ordinary write instrumentation). Combined allocation still consumes reserved disk space and does not move allocation outside the device-locked transaction. Native trace records 1158 vs 1214 COMMIT statements and 961 vs 1127 parent Binlog syncs; observed COMMIT/sync ratio falls from 1.205 to 1.077. This is not an exact group size, since COMMIT includes other transactions and not every COMMIT requires a log sync. Do not assert improved batch formation. Cache status spills 899 -> 0 in this pair; even with cache file instrumentation enabled, the write counters remained zero in baseline despite nonzero disk-use status, so they are not reliable for attribution. No exact temporary file byte count claimed.

## Decision

Keep all candidates opt-in, no production default change. Strong and consistent reduction of data-file write accounting and DML tail; cache spills eliminated. Across 12 untraced trials SOS zero drops and durable history/nonce accounting passed. COMMIT P99 improves on the arithmetic mean, but worst candidate still exceeds best baseline in each experiment. No stable non-regression proof or crash/power-loss test, no full CI. Do not enlarge concurrency, weaken durability, or introduce commit delay to force batch formation. Next: controlled sustained growth / fragmentation and crash/recovery verification of native allocation, matched warm baseline for Binlog lock/queue and exact durable group composition (Xid plus native sync), only then consider a bounded Group Commit policy.

Raw evidence: `~/projects/yihe-commit-tail-evidence-20261128/storage-allocation-binlog-cache-evidence.tar.gz`, SHA256 `ab2cdd86355ee2cf21168485d62eaa03a69abcef17dd7a6ac33e0429164b178d`. Relevant Go package tests and both Python regression suites passed. Isolated server settings restored (initialization ON, cache 32768, durability 1/1, ordered commits, zero group delay). Prior temporary-directory cleanup was blocked, so the disposable instance and directory remain retained.
