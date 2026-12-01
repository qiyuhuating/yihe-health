# Binlog write-parent batches, allocation recovery, and offline capacity reservation

2026-11-28. LEADER WSL2 through PowerShell 7/Shellway, base f426d24. MySQL 8.4.13 and Go 1.27.4, 256 MiB buffer pool and redo, O_DIRECT, Doublewrite ON, innodb_flush_log_at_trx_commit=1, sync_binlog=1, binlog_order_commits=1. All work on disposable socket-only instances. Ordinary signed HTTP workload, original encrypted TEXT history, independent latest payload, eight health producers; 960 offered 64-row health uploads, 200 SOS, real login/profile. No application grouping, concurrency restriction, weakened durability, or production schema changes. ABBA restores same logical fixture each arm; drain before/after traffic. Arithmetic mean of per-arm P99, not pooled distribution. Native diagnostics measured separately.

## Exact Binlog byte accounting and write-parent membership

Export SHOW BINLOG EVENTS byte interval and Xid positions; Go exporter now records GTID-to-Xid ranges too. For completed diagnostic windows generated before that change, recover GTID/ANONYMOUS_GTID and XID boundaries from 19-byte headers only, validate contiguous event positions and exact Xids against SQL metadata. Preserve original boundary exports as binlog-boundaries-exported.json, enrich binlog-boundaries.json with derived ranges. No binlog row payload retained in evidence. Metadata-only reanalysis matches raw-header analysis for all three windows.

Join native file operation metadata to waits by THREAD_ID and EVENT_ID, require serial nonoverlapping write intervals and exact append-byte sum. Consecutive writes from same statement parent form a write span; each entire GTID-to-Xid range must lie within one span. A span is observed emission by a native parent statement, not an asserted exact internal flush/sync queue. For each nonoverlapping sync interval, completed writes before sync start define lower eligible byte frontier; writes started by sync end define upper possible frontier. Interval overlaps leave ambiguity; do not infer exact membership or physical NAND persistence. All final frontiers reconcile all Xids. Native wait timestamps use the same wait clock, not statement clock; small cross-thread clock error remains possible.

| Native diagnostic | Xids | File bytes reconciled | Writes | Syncs | Fully assigned Xids to write-parent spans | Write spans | Unambiguous sync-eligible Xid membership | Ambiguous sync intervals |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| group-native-A | 1293 | 55943507 | 8139 | 1284 | 1293 | 1284 | 1109 | 325 |
| group-native-B | 1267 | 55346851 | 8000 | 1103 | 1267 | 1204 | 725 | 725 |
| reserve-native | 1280 | 56043432 | 8108 | 1193 | 1280 | 1219 | 789 | 697 |

| Write-parent span size | Zero delay | 100 us delay / count 4 | Offline reserve, zero delay |
|---:|---:|---:|---:|
| 1 | 1275 | 1154 | 1164 |
| 2 | 9 | 42 | 50 |
| 3 | 0 | 7 | 4 |
| 4 | 0 | 0 | 1 |
| 8 | 0 | 1 | 0 |

All 3840 Xid ranges are assigned to write-parent spans without crossing a parent boundary. Exact internal sync-queue membership still unresolved for overlapping writes. Aggregate Xid/sync ratio changes 1.007 -> 1.149 under delay; this is descriptive, not exact queue size. The reserve diagnostic sees more multi-Xid write spans than the zero-delay nonreserve diagnostic, but diagnostic variability prevents a causal claim about group formation.

## Group Commit scheduling ABBA

Both A and B use Linux allocation OFF, 8/16 MiB extents, 128 KiB cache. A zero delay/count; B sync delay 100 microseconds and early count 4. No other workload change. A1/B1/B2/A2 all SOS 200/200, zero binlog cache spills.

| Arm | Health success | SOS success | COMMIT P99 upper ms | SOS P99 ms | Health P99 ms | Lock P99 ms | Events/s | Data B/event |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| A1 | 943 | 200 | 45.709 | 245.040 | 152.156 | 76.958 | 4906.83 | 1554.46 |
| B1 | 957 | 200 | 25.119 | 51.075 | 111.530 | 52.610 | 4958.67 | 1594.58 |
| B2 | 958 | 200 | 12.023 | 29.277 | 63.877 | 23.259 | 4958.96 | 1626.86 |
| A2 | 955 | 200 | 12.023 | 58.154 | 84.548 | 22.042 | 4936.47 | 1617.76 |

Midpoints: COMMIT 28.866 -> 18.571 ms (-35.67%), SOS 151.597 -> 40.176 (-73.50%), health 118.352 -> 87.703 (-25.90%), lock hold 49.500 -> 37.935 (-23.36%), throughput +0.76%, history INSERT P99 +152.30%, data B/event +1.55%. B1 worse than best A2 COMMIT. Separate native A/B COMMIT P99 10.853 -> 39.643 ms; COND_done 62.068 -> 3115.068 ms, LOCK_log 180.966 -> 1052.459 ms, LOCK_sync 294.656 -> 1781.954 ms (cumulative health-associated threads). Reject fixed delay as default. Same aggregate instruments enabled in both arms; detailed histories disabled during performance rounds.

## Offline reserve ABBA

Both arms use optimized allocation and cache, zero group delay. Candidate on empty fixture: ALTER TABLE health_sample FORCE, AUTOEXTEND_SIZE=8M; ALTER TABLE health_change FORCE, AUTOEXTEND_SIZE=64M; restore history AUTOEXTEND_SIZE=16M. Baseline applies 8/16 MiB metadata only. Require empty exclusive fixture and check actual size. Scratch two-row table: FORCE rebuild grows to 8 MiB; restore 4 MiB extend setting, size stays 8 MiB, both rows preserved. CREATE TABLE with AUTOEXTEND_SIZE allocates initial extent, ALTER metadata alone does not. Rebuild cost separately measured, never run automatically on a populated production history table. MySQL manual: https://dev.mysql.com/doc/refman/8.4/en/innodb-tablespace-autoextend-size.html

| Arm | Health success | SOS success | COMMIT P99 upper ms | SOS P99 ms | Health P99 ms | Lock P99 ms | Events/s | Data B/event |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| A1 | 958 | 200 | 23.988 | 41.723 | 85.165 | 33.039 | 4901.26 | 1534.13 |
| B1 | 956 | 200 | 13.183 | 29.323 | 70.962 | 23.038 | 4884.96 | 1544.30 |
| B2 | 958 | 200 | 25.119 | 39.286 | 101.592 | 46.765 | 4883.44 | 1588.38 |
| A2 | 957 | 200 | 27.542 | 46.894 | 109.150 | 53.721 | 4916.04 | 1718.44 |

Midpoints: COMMIT 25.765 -> 19.151 ms (-25.67%), SOS 44.309 -> 34.305 (-22.58%), UPSERT 14.299 -> 8.195 (-42.69%), history INSERT 1.999 -> 1.906 (-4.68%), lock hold 43.380 -> 34.901 (-19.55%), throughput -0.50%, traffic data bytes/event -3.69%. B2 COMMIT 25.119 exceeds best A1 23.988. Two rebuild operations plus metadata reset take 121.891/114.752 ms; maintenance phase including drain and snapshot 971.324/862.681 ms; candidate each data-file write bytes 2129920, Doublewrite 2097152, redo 262656, Binlog 727. Baseline maintenance phase 1048.914/238.182 ms, data writes 2195456/0 (background variation). Traffic accounting excludes this separately logged cost. No claim of savings for populated tables or indefinite capacity.

Reserve native diagnostic: 959 accepted health uploads, 61376 durable health events, no observed file writes or syncs directly parented to any UPSERT or history INSERT. COMMIT P99 30.110 ms, 1280 Xids, 1193 file syncs. No proof of elimination beyond reserved capacity or exact sync group membership. Keep as offline provision/maintenance experiment only.

## Process-crash recovery

Controller starts a new owned, private socket-only mysqld child, validates pid file and exact data-directory argument, kills only that child with SIGKILL after the writer publishes an fsynced witness and a separate readiness marker, restarts same data directory. Original benchmark server never killed. Writer 512 batches x 128 rows, 64 groups of fresh identities each revised 8 times. Full original encryption. Verify authenticated history record identities, versions, values and timestamps in order, SHA256 of authenticated history and current samples and latest projection, exact current count, monotonic cursor and reference integrity. Leave 128 fresh records pending; separate connection confirms committed history count unchanged. Crash with pending transaction and restart logs XA recovery. Recover identical 65536 history / 8192 current and cursor 65664, absent all 128 pending records. Retry accepts 128 once, replay detects all 128 duplicates, final cursor 65792. Real process crash, not power failure or a kill timed within fallocate. No claim of testing storage-controller write-cache loss.

## Controlled sequential growth and fragmentation

Two fresh MySQL children with identical 128 KiB binlog cache and unchanged durability; default initialization and extent sizing vs allocation OFF with 8/16 MiB extent sizing. Same deterministic 512 batches and 65536 accepted history/8192 current. Both exact authenticated history/current/latest witness hashes and cursor match. Clean shutdown before filefrag -v. Filesystem extents are guest ext4 mapping, not physical SSD mapping or InnoDB B-tree fill ratio. One paired sequential experiment, not long-duration or ABBA.

| Metric | Default | Allocated |
|---|---:|---:|
| Current file MiB | 19 | 24 |
| History file MiB | 52 | 64 |
| Current filefrag extents | 19 | 8 |
| History filefrag extents | 37 | 6 |
| 512-batch write time ms | 7678.218 | 12815.023 |

Fewer file extents but more reserved disk space and slower observed sequential growth (+66.90%). Retain as negative result. Do not generalize from 65k records to long-term fragmentation or stable throughput.

## Decision

No production defaults changed. Reject forced 100 us Group Commit delay; improvements in one ABBA mean do not survive native diagnostic. Linux allocation/caching and offline initial reservation merit continued validation, but strict every-arm COMMIT non-regression not established and sequential growth regression unresolved. Avoid frequent FORCE rebuild, never prefill fake historical records or write .ibd files outside InnoDB. Next isolate actual sync-stage queue via instrumented MySQL build or supported native probes, compare warm sustained workloads, and determine capacity low-watermark from actual growth/fragmentation; maintain zero SOS drops and full durability. No full CI, physical power-loss drill or remote push.

Raw evidence: `~/projects/yihe-commit-tail-evidence-20261128/binlog-batches-allocation-recovery-evidence.tar.gz`, SHA256 `c2aecad0117882c4e332015a83f287e8e0543a0c1e7dd47756bd2c486cc27554`. Relevant Go package tests and three Python regression suites passed. Final exporter event names verified against the live native log; captured windows reanalyzed with verified header-derived transaction ranges. Original benchmark instance settings restored to 1/1, initialization ON, cache 32768, ordered commits, zero delay, Doublewrite ON.
