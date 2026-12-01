# Binlog serial stage envelopes and foreground Redo experiment

2026-11-28. LEADER WSL2, MySQL 8.4.13, Go 1.27.4, base 6531f30. Original encrypted TEXT history and independent latest, eight logical health workers, 960 offered signed 64-sample health uploads and 200 signed SOS per arm, login/profile workload. Both arms use offline reserved 8 MiB health_sample and 64 MiB health_change, 8/16 MiB subsequent extension, innodb_extend_and_initialize=OFF, 128 KiB binlog cache, zero artificial Group Commit delay/count, innodb_thread_concurrency=0, innodb_log_write_ahead_size=8192, O_DIRECT, 256 MiB buffer pool and redo. Durability 1/1, ordered commits, Doublewrite ON. Every arm restores identical logical fixture; drain before/after measured traffic. No application request grouping or concurrency restriction.

MySQL ordered commit flushes storage-engine logs in the flush phase, writes the Binlog caches, synchronizes the Binlog, then performs ordered commits. Source reference: https://dev.mysql.com/doc/dev/mysql-server/8.4.11/binlog_8h_source.html . Candidate disables only innodb_log_writer_threads, allowing foreground Redo writing/flushing instead of dedicated worker handoffs; MySQL 8.4 documents this as a dynamic option potentially useful at low concurrency: https://dev.mysql.com/doc/refman/8.4/en/optimizing-innodb-logging.html .

## Untraced ABBA

| Arm | Writer threads | Health success | SOS success | COMMIT P99 upper ms | SOS P99 ms | Health P99 ms | Device lock P99 ms | Events/s | Redo B/event |
|---|---|---:|---:|---:|---:|---:|---:|---:|---:|
| A1 | ON | 837 | 189 | 398.107 | 776.778 | 394.474 | 212.520 | 4266.061 | 1778.705 |
| B1 | OFF | 926 | 195 | 54.954 | 529.330 | 272.728 | 90.397 | 4840.105 | 1597.149 |
| B2 | OFF | 957 | 200 | 18.197 | 36.879 | 93.451 | 32.989 | 4947.682 | 1600.226 |
| A2 | ON | 958 | 200 | 11.482 | 21.621 | 59.648 | 24.150 | 4959.792 | 1850.338 |

A1 and B1 have 11 and 5 SOS client queue drops; A2 and B2 zero. The four tests pass their workload accounting, NOT the SOS/performance acceptance gate. Mean per-arm COMMIT P99 upper 204.794 -> 36.576 ms is dominated by A1 instability and must not be interpreted as proven -82.14% performance gain. Both B arms worse than fastest A2; candidate B1 fails zero SOS drops. Redo B/event -11.90%, data -2.04%, Binlog essentially unchanged, throughput arithmetic mean +6.09%. No cache spills. No default change.

## Native stage envelopes

Native detail separate from ABBA; no direct kernel uprobes (tracefs permissions and no effective capabilities). Match same-thread native STATEMENT parent and unique ordered LOCK_log/LOCK_sync/LOCK_commit acquisitions. Flush envelope is end of LOCK_log acquisition to start of LOCK_sync acquisition, Sync envelope end of LOCK_sync acquisition to start of LOCK_commit acquisition. These are observable boundary intervals, NOT exact mutex hold times. Reject missing, repeated or reversed boundary pairs. Charge same-parent file wait intervals only within that envelope; union to avoid double counting. Foreground waits and background activity cannot be assumed disjoint CPU time. Cross-thread file overlap uses native wait clock only, not statement clock, and is association not causal attribution. No exact internal sync queue member claims.

| Diagnostic | Writer ON | Writer OFF |
|---|---:|---:|
| flush envelope count | 1218.000 | 1243.000 |
| flush envelope mean_ms | 3.531 | 2.667 |
| flush envelope p50_ms | 2.921 | 2.323 |
| flush envelope p99_ms | 11.800 | 10.120 |
| flush envelope max_ms | 204.656 | 14.998 |
| flush top 1% mean wall ms | 29.336 | 11.286 |
| flush top 1% mean redo_sync ms | 0.000 | 5.908 |
| flush top 1% mean binlog_sync ms | 0.000 | 0.000 |
| flush top 1% mean binlog_write ms | 0.085 | 0.080 |
| sync envelope count | 1217.000 | 1243.000 |
| sync envelope mean_ms | 4.975 | 5.252 |
| sync envelope p50_ms | 4.777 | 4.850 |
| sync envelope p99_ms | 11.708 | 10.149 |
| sync envelope max_ms | 26.588 | 20.071 |
| sync top 1% mean wall ms | 13.918 | 11.882 |
| sync top 1% mean redo_sync ms | 0.000 | 0.000 |
| sync top 1% mean binlog_sync ms | 13.901 | 11.860 |
| sync top 1% mean binlog_write ms | 0.000 | 0.000 |
| redo_sync count | 4929.000 | 1355.000 |
| redo_sync mean_ms | 1.788 | 2.380 |
| redo_sync p50_ms | 1.772 | 2.103 |
| redo_sync p99_ms | 4.702 | 5.292 |
| binlog_sync count | 1218.000 | 1243.000 |
| binlog_sync mean_ms | 4.965 | 5.237 |
| binlog_sync p50_ms | 4.773 | 4.842 |
| binlog_sync p99_ms | 11.680 | 10.143 |
| binlog_sync_overlaps_redo count | 956.000 | 564.000 |
| binlog_sync_overlaps_redo mean_ms | 5.441 | 5.802 |
| binlog_sync_overlaps_redo p50_ms | 5.508 | 5.735 |
| binlog_sync_overlaps_redo p99_ms | 11.983 | 10.821 |
| binlog_sync_no_redo_overlap count | 262.000 | 679.000 |
| binlog_sync_no_redo_overlap mean_ms | 3.227 | 4.768 |
| binlog_sync_no_redo_overlap p50_ms | 2.747 | 4.722 |
| binlog_sync_no_redo_overlap p99_ms | 7.629 | 7.985 |
| health-associated COND_done cumulative ms | 1342.789 | 373.930 |
| health-associated LOCK_log cumulative ms | 786.423 | 360.072 |
| health-associated LOCK_sync cumulative ms | 1032.384 | 1161.411 |
| health-associated LOCK_commit cumulative ms | 16.042 | 19.858 |

ON/OFF direct native COMMIT P99 28.653/22.247 ms, maxima 215.253/41.416 ms, 950/959 accepted health, 200/200 SOS in each, 60800/61376 durable events. Both native histories below capacity. Flush envelope rejected 23/32 pairs, Sync 1/0. With OFF, 2943.388 ms direct Redo sync time inside the observed flush envelopes (ON uses background threads, so zero direct parent time does not mean zero Redo cost). Sync envelope top 1% means 13.918/11.882 ms, of which direct Binlog sync 13.901/11.860 ms. This demonstrates file sync dominates those slow Sync envelopes. LOCK_commit is minor cumulative compared with other waits. Keep ordered commits.

| Native byte reconciliation | ON | OFF |
|---|---:|---:|
| xid_count | 1278 | 1287 |
| write_bytes | 55528898 | 56050895 |
| writes | 8052 | 8142 |
| syncs | 1218 | 1243 |
| confirmed_final_frontier | 1278 | 1287 |
| unambiguous_membership_count | 912 | 857 |
| ambiguous_intervals | 542 | 673 |

All 1278/1287 Xids assigned to full write-parent spans, none unresolved. Xid/sync ratio 1.049/1.035; no improved group formation. Native redo sync count 4929 -> 1355 (-72.51%), but Binlog sync 1218 -> 1243; Binlog mean sync duration 4.965 -> 5.237 ms. Foreground handoff reduces measured Redo calls, shifts some contention toward LOCK_sync. Separate native diagnostic pair is not a latency ABBA.

## Decision

Reject disabling dedicated Redo writer threads as default. Preserve durability, ordering and original concurrency. The current physical limit is Binlog sync time plus upstream Redo/flush competition; avoid optimizing the relatively small final ordered-commit lock. Next test reduction of actual Binlog payload cost (lossless transaction compression with replay verification) or host/device sync scheduling with controlled warm baselines, no artificial commit delay. More direct internal stage instrumentation needs an authorized trace environment or instrumented native build. No production changes, full CI or remote push.

Raw evidence: `~/projects/yihe-commit-tail-evidence-20261128/binlog-redo-stage-envelopes-evidence.tar.gz`, SHA256 `06de7a0a30781ab8211d5cd95541240c62de9e498b0e8af456cd7551b104000d`. Relevant Go package tests and four Python regression suites pass. Settings restored: writer ON, initialization ON, cache 32768, durability 1/1, ordered commits, zero delay, Doublewrite ON.
