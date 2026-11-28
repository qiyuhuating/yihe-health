# MySQL storage-engine wait attribution and tablespace growth experiment

2026-11-28. LEADER WSL2 (via Windows PowerShell 7/Shellway), original repository 39b1f0e. MySQL 8.4.13, Go 1.27.4, GOMAXPROCS=8, 256 MiB buffer pool and redo, O_DIRECT, Doublewrite on, innodb_flush_log_at_trx_commit=1, sync_binlog=1, binlog_order_commits=1; binlog group delay/count both zero. Exclusive disposable Unix socket server, pristine fixture restored independently each arm. Eight device producers, 960 independently signed 64-sample health uploads and 200 signed SOS per arm, real login/profile workload. No health grouping, existing-row UPDATE, start-permit gate, alternate encoding or index. All admitted successes checked against durable history and nonce counts. No production DDL or configuration change.

## Correct the measurement clock domain

Old native trace compared normalized statement and wait TIMER_START/TIMER_END directly. In the new detailed run, a verified parent statement and its child lock wait differed in origin by about 3.4 s; the wait interval appeared entirely outside its parent. Performance Schema statement and wait timers have distinct origins/rates (recorded performance_timers). Cross-domain overlap and apparent zero same-thread waits in earlier reports are invalid. The old exporter also clipped waits using statement markers, so file-event sample coverage was incomplete. Correct legacy exporter: freeze histories and export full captured wait stream; disable cross-clock overlap metrics. Independent elapsed times, aggregate write counters and controlled pressure comparisons remain. The corrected legacy analyzer still reports within-file-timer statistics and within-statement-timer overlap, not attribution.

New trace: capture statement event IDs, CPU_TIME, LOCK_TIME, wait event IDs and native NESTING_EVENT_ID/TYPE. Match the exact thread and statement ID, follow captured WAIT ancestors; unresolved ancestors are not guessed. Union nested intervals only within the wait timer domain. File targets use basename, operation and bytes, not SQL text or payload. Freeze both histories before export, refuse full history rings. Prepared health statement labels inferred from exact BEGIN/COMMIT pairs, 64-row batch count, expected first-insert count and accepted revision counts, not SQL_TEXT (prepared Execute lacks SQL text). CPU_TIME calibration is approximate and some short statements report CPU greater than wall; never interpret residual as exact runnable delay or add potentially overlapping CPU/spin and wait times.

## Broad synchronization summary

Broad mode enables all available InnoDB synchronization instruments plus Binlog and file instruments but disables wait-history recording. Use only cumulative wait summaries, not the stale wait-history occupancy from a previous run. First detailed attempt saturated the 1,000,000-entry ring and was rejected. Narrow detail omits extremely high-frequency index_tree_rw_lock and log_sn_lock, retaining those in broad summary. Pre-warm 16 existing idle-pool connections in subsequent diagnostic runs to make full OS thread coverage possible; do not alter production pool limits. Broad and detailed instrumentation have different overhead; do not compare their wall latency as performance A/B.

| Health-thread resource | Broad ms | Broad warm ms | Broad warm acquisitions |
|---|---:|---:|---:|
| wait/io/file/sql/binlog | 4697.989 | 7263.713 | 8757 |
| wait/synch/cond/sql/MYSQL_BIN_LOG::COND_done | 1492.999 | 5098.930 | 487 |
| wait/synch/mutex/sql/MYSQL_BIN_LOG::LOCK_log | 1586.273 | 3166.669 | 1048 |
| wait/synch/mutex/sql/MYSQL_BIN_LOG::LOCK_sync | 608.835 | 1337.873 | 1025 |
| wait/synch/sxlock/innodb/index_tree_rw_lock | 22.127 | 161.614 | 821068 |
| wait/synch/sxlock/innodb/fil_space_latch | 22.156 | 50.133 | 9511 |
| wait/synch/mutex/innodb/trx_mutex | 46.267 | 45.716 | 2874832 |
| wait/synch/sxlock/innodb/hash_table_locks | 28.161 | 27.059 | 2017659 |

Health-related foreground threads also execute other requests over the interval; counters are cumulative across those threads, not exclusively health statement latency. The B+ tree acquisition count is high but cumulative wait small compared with Binlog; one worst index tree wait reached 34.082 ms in the warm broad run, so no universal claim of absence.

## Detailed parent-event trace

Warm diagnostic: 938 health successes, 200 SOS successes, 60,032 durable events, 1,138 committed nonces, 1,200 COMMIT statements. Initial detailed export incorrectly clipped by statement timer; recovered complete history before ring overflow (393,260/1,000,000 entries), with 335,515 timed sync/file rows. Retain both flawed original and recovered evidence; only recovered parent-event trace used below. Final exporter fixed and independently used in both extent traces.

| Stage | Native P99 ms | Top 1% mean wall ms | CPU ms | Sync waits ms | File waits ms | Approx. residual ms |
|---|---:|---:|---:|---:|---:|---:|
| current_upsert | 56.004 | 67.406 | 5.895 | 1.762 | 8.711 | 51.038 |
| history_insert | 53.325 | 65.820 | 4.141 | 0.003 | 14.734 | 46.942 |
| commit | 29.623 | 35.557 | 0.754 | 14.549 | 8.839 | 11.502 |

Slow UPSERT: health_sample.ibd sync 8.048 ms and write 0.663 ms, fil_space_latch exclusive 1.760 ms; slow history INSERT: health_change.ibd sync 13.342 ms and write 1.393 ms. Slow COMMIT: Binlog sync 8.756 ms, COND_done 4.638 ms, LOCK_log 4.447 ms, LOCK_sync 4.135 ms, LOCK_commit 1.329 ms. These are native parent-event waits, not speculative time overlap. Some uninstrumented engine waits/host pauses remain; background log thread waits are not directly charged to statement parents.

## Guest scheduling

Before/after /proc/<pid>/task/<tid>/schedstat with P_S thread ID, TID and proc stat start tick identity. Initial non-warmed run covered 1/11 workload threads and is not adequate for a scheduler conclusion. Warm broad: 11/11, CPU 13275.630 ms, runnable wait 44.150 ms; warm detail: 11/11, CPU 13401.188 ms, runnable wait 55.014 ms. Guest runnable delay is about 0.33%/0.41% of CPU+runqueue time. These are whole-thread interval deltas, not statement-local scheduling. WSL kernel exposes counters but not sched_schedstats sysctl; Windows host/hypervisor scheduling pauses are not measured. No CPU affinity or priority changes.

## Extent sizing intervention

Verified ALTER TABLE AUTOEXTEND_SIZE=32M on a disposable probe updates metadata without immediately enlarging an existing 112 KiB file. Test A uses existing default (AUTOEXTEND_SIZE=0); test B ALTER TABLE health_sample AUTOEXTEND_SIZE=8M and health_change AUTOEXTEND_SIZE=16M on disposable schema only. Initial sizes 224 KiB and 128 KiB, respectively, unchanged. Final file size includes growth and full write accounting includes traffic and deferred dirty-page drain; normalized by durable accepted events. No preallocation outside the measured period and no change to 1/1 durability. Native trace disabled in ABBA; server restarted before these trials to restore default instrumentation. Same binary and fixed offered load, no concurrent builds. Arithmetic mean of per-run percentiles, not pooled.

| Arm | Health success | SOS success | UPSERT P99 ms | History INSERT P99 ms | COMMIT P99 upper ms | SOS P99 ms | Events/s | Data B/event | History file MiB |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| A1 | 931 | 200 | 54.776 | 40.726 | 41.687 | 83.012 | 4762.56 | 2647.99 | 52 |
| B1 | 956 | 200 | 12.661 | 2.030 | 39.811 | 51.999 | 4937.62 | 2832.60 | 64 |
| B2 | 931 | 200 | 22.222 | 2.100 | 104.713 | 145.070 | 4806.45 | 2874.29 | 64 |
| A2 | 955 | 200 | 30.984 | 20.723 | 13.804 | 47.183 | 4939.79 | 2730.13 | 56 |

Midpoints: UPSERT P99 42.880 -> 17.442 ms (-59.32%), history INSERT 30.725 -> 2.065 ms (-93.28%); both B lower than both A for both stages. COMMIT upper 27.745 -> 72.262 ms (+160.45%), SOS P99 65.097 -> 98.535 ms (+51.36%), health end-to-end P99 225.337 -> 181.184 ms (-19.59%), throughput +0.43%, data +6.11%, Doublewrite -0.53%, redo -2.88%, binlog -0.02%, health_change table bytes/event +10.31%, health_sample table bytes/event -2.04%. Both A and B SOS 400/400. History file 52/56 MiB A vs 64/64 MiB B. Reject default change: local DML improvement is reproducible but whole-transaction tail and write-volume gate fail. Host/background variability remains.

## Native mechanism validation, separate two runs

Both runs use the corrected frozen parent-event exporter. Default: 947 health successes, 200 SOS, 60608 history events; 346349/1000000 waits and 60345/100000 statements. Large: 959 health, 200 SOS, 61376 history; 378123/1000000 waits and 65060/100000 statements. Both matched all relevant foreground OS threads (9/9 and 8/8). Not a separate latency ABBA.

| Direct parent file operation | Default count | Large count | Default total ms | Large total ms |
|---|---:|---:|---:|---:|
| health_sample.ibd.sync | 50 | 1 | 216.018 | 5.604 |
| health_change.ibd.sync | 70 | 4 | 266.753 | 25.852 |
| binlog.000002.sync | 1183 | 1156 | 3910.407 | 7125.547 |

Native UPSERT P99 32.291 -> 11.296 ms; history INSERT 22.082 -> 2.300 ms; COMMIT 23.697 -> 25.026 ms. DML table growth write bytes: health_sample 8,044,544 -> 8,159,232; history 58,589,184 -> 66,977,792. Fewer syncs and more bytes strongly support tablespace expansion as a DML tail contributor. File sync is observed within the exact statement, not proof of a physical NAND flush or allocation kernel call. Background host variation and greater write burst size may influence Binlog waits; this pair does not prove the extra allocation caused the COMMIT regression.

## Decision

Keep both extent flags test-only and default OFF. Next target: move extent growth outside device-locked transaction paths using measured bounded spare capacity and verify no write/space explosion; separately test Binlog group-commit queue behavior under unchanged durability and ordering, with exact parent-event diagnosis and ABBA acceptance. Investigate host pause if unresolved tails persist. No production migration, remote push, full CI or physical power-loss testing.

Raw evidence on LEADER: `~/projects/yihe-commit-tail-evidence-20261128/engine-waits-extent-evidence.tar.gz`, SHA256 `3f44388a1e5af2a599307d49bf2d455beef5bed93eac6f42f21e6bc9d0706bf0`. Corrected legacy native capture passed (100624/1000000 waits, 60126/100000 statements); relevant Go package tests and both Python analysis regression suites passed.
