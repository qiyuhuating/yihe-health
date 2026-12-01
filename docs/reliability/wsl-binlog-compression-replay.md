# Binlog transaction compression, replay and physical batch accounting

2026-11-28. LEADER WSL2 via PowerShell 7 / Shellway, base 173a7f1. MySQL 8.4.13 and Go 1.27.4, original encrypted TEXT history, independent latest payload, eight logical health workers, 960 offered signed 64-sample health uploads and 200 signed SOS per arm plus login/profile. Identical offline reservation 8 MiB current / 64 MiB history, 8/16 MiB growth, native allocation OFF, 128 KiB Binlog cache, dedicated Redo writer ON, zero artificial group delay, 256 MiB buffer pool/redo, O_DIRECT, full ordered durability 1/1 and Doublewrite ON. Candidate changes only binlog_transaction_compression from OFF to ON, Zstd level 3. Global setting before fixture connections, verify session configuration and actual ZSTD counter deltas. Full file write accounting including deferred dirty-page drain. MySQL reference: https://dev.mysql.com/doc/refman/8.4/en/binary-log-transaction-compression.html . No production configuration changes.

## Four untraced ABBA arms

| Arm | Health success | SOS success | COMMIT P99 upper ms | SOS P99 ms | Health P99 ms | Lock hold P99 ms | Events/s | Binlog B/event |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| A1 | 918 | 200 | 114.815 | 172.707 | 249.018 | 136.559 | 4680.940 | 913.277 |
| B1 | 958 | 200 | 41.687 | 84.680 | 152.234 | 73.903 | 4916.561 | 498.123 |
| B2 | 947 | 200 | 43.652 | 135.320 | 138.251 | 67.805 | 4922.427 | 498.229 |
| A2 | 957 | 200 | 10.965 | 22.680 | 59.719 | 26.120 | 4932.276 | 913.391 |

All four arms pass durable history/nonce accounting, zero SOS drops and zero cache spills. Arithmetic mean of per-arm percentiles (not pooled): COMMIT -32.15%, health -5.91%, SOS +12.60%, device lock -12.89%, throughput +2.35%, Binlog bytes/event -45.45%, data/Doublewrite bytes/event +1.32%, Redo bytes/event -0.17%. A1 COMMIT upper 114.815 ms versus A2 10.965 ms demonstrates baseline variability; both compressed arms slower than best baseline. Do not interpret the midpoint COMMIT gain as established non-regression. Reject default activation.

| Arm | Zstd transactions | Compressed payload bytes | Uncompressed payload bytes | Actual Binlog interval bytes |
|---|---:|---:|---:|---:|
| A1 | 0 | 0 | 0 | 53481507 |
| B1 | 1274 | 30393106 | 55785132 | 30540890 |
| B2 | 1267 | 30049665 | 55152812 | 30196637 |
| A2 | 0 | 0 | 0 | 55943362 |

## Native diagnostic pair, independent of ABBA

| Metric | OFF | ON |
|---|---:|---:|
| redo_sync count | 6408.000 | 3767.000 |
| redo_sync p50_ms | 1.122 | 2.105 |
| redo_sync p99_ms | 4.064 | 5.629 |
| binlog_sync count | 1239.000 | 1217.000 |
| binlog_sync p50_ms | 3.748 | 5.956 |
| binlog_sync p99_ms | 10.272 | 12.389 |
| binlog_sync_overlaps_redo count | 934.000 | 1089.000 |
| binlog_sync_overlaps_redo p50_ms | 4.005 | 6.080 |
| binlog_sync_overlaps_redo p99_ms | 10.651 | 12.973 |
| binlog_sync_no_redo_overlap count | 305.000 | 128.000 |
| binlog_sync_no_redo_overlap p50_ms | 3.319 | 4.625 |
| binlog_sync_no_redo_overlap p99_ms | 6.205 | 8.560 |
| flush envelope p50_ms | 2.197 | 3.865 |
| flush envelope p99_ms | 8.065 | 11.787 |
| sync envelope p50_ms | 3.769 | 5.977 |
| sync envelope p99_ms | 10.303 | 12.395 |
| health-associated COND_done cumulative ms | 1451.438 | 811.837 |
| health-associated LOCK_log cumulative ms | 545.006 | 989.904 |
| health-associated LOCK_sync cumulative ms | 815.986 | 1674.228 |
| health-associated LOCK_commit cumulative ms | 0.036 | 16.932 |

COMMIT P99 29.670 -> 28.927 ms, P50 6.466 -> 12.193 ms. Native A: 948 accepted health requests with 64 duplicate rows, 60608 durable history events. Native B: 957 accepted health, 61248 durable events. Both SOS 200/200. File-sync P99 10.272 -> 12.389 ms; Sync envelope top-tail means 12.853/15.078 ms, direct Binlog sync 12.827/15.060 ms. Less payload does not establish faster sync. Binlog sync is slower when overlapping Redo sync in both runs (same wait timer domain, association only). Native histories below capacity. No measured improvement in physical flush latency.

## Compressed Binlog recovery

Supervisor creates two fresh private socket-only MySQL children. Source compresses real protected health writes: 128 rounds of 128 records, 16384 accepted encrypted history and 2048 current rows, exact cursor 16384. Source statistics 640 compressed transactions, 7741728 compressed / 13255115 uncompressed bytes. Entire 7917765-byte source Binlog streamed through mysqlbinlog --verify-binlog-checksum --skip-gtids to a fresh target with compression OFF, full durability maintained. Target migration and data restored from source log, not copied files. Both native processes exited cleanly. Exact authenticated history/current/latest SHA256 witness identical; duplicate last batch recognized 128/128 and witness unchanged. No data payload retained in archive. This is logical Binlog replay validation, not replication failover or physical power-loss test.

## Compression-aware physical boundaries

SHOW BINLOG EVENTS returns Transaction_payload followed by expanded logical events at identical physical end offset. Accept exactly one inner Xid before next physical event; reject discontinuity, missing Xid, incomplete range. Cross-check against native binary header type 40 and GTID ranges, not inner synthetic positions. Existing uncompressed path preserved. Added regression for type 40. Third detailed diagnostic after exporter change, 956 health successes, 200 SOS, 1292 compressed transactions. Byte reconciliation 30491669, 3201 write operations, 1288 syncs, final eligible frontier 1292, all 1292 ranges assigned to 1289 write-parent spans (1286 single, three double), 1153 unambiguous sync-eligible memberships, 262 ambiguous sync intervals. Exact observed write-parent membership only, not exact internal sync-stage queue. COMMIT native P99 10.926 ms: independent diagnostic, not an ABBA performance guarantee.

## Windows host observation and limits

PowerShell 7 non-admin account, CT1000P3PSSD8 SSD, one visible physical disk C:/D:, WPR installed but not recording; no privileged ETW capture performed. Supplemental 20 counter snapshots using Win32_PerfRawData_PerfDisk_PhysicalDisk _Total, raw counter deltas at approximately 1-second intervals. 13301 writes and 277272576 bytes; weighted average write 0.125931 ms, maximum interval mean 0.334123 ms, maximum sampled queue 1. Separate host observation near/after extra native diagnostic, not precisely aligned per transaction. These are aggregate write counters, not individual flush latency, not proof of absent host storage tail. No exact Windows host request mapping or MySQL internal sync-queue membership. No new Redo mode adoption or retest under a demonstrated stable host condition.

## Decision

Keep transaction compression opt-in pending stable SOS and COMMIT non-regression. Lossless replay and ~45% lower Binlog bytes/event established in this fixture; sync latency remains dominant and highly variable. Maintain dedicated writer ON, ordered commits, durability 1/1, zero artificial delay. Next: acquire authorized Windows ETW DiskIO/FileIO/WSL VHDX flush correlation; controlled warm A/A and ABBA with consistent host load, compare Zstd levels 1/3 only if CPU/flush tradeoff warrants; isolate Redo and Binlog actual device contention without lowering durability. No full CI, remote push or production change.

Raw evidence: `~/projects/yihe-commit-tail-evidence-20261128/binlog-compression-replay-evidence.tar.gz`, SHA256 `703103256c756c8dc0d5ab3b4486fe24e52f8d887713ac89fe9d9d17cf127d3d`. Relevant Go packages and four Python regression suites passed. Isolated server settings restored: compression OFF level 3, writer ON, initialization ON, cache 32768, durability 1/1, ordered commits, zero delay, Doublewrite ON.
