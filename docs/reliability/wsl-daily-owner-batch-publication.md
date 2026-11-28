# Same-owner daily projection publication batching

2026-11-28. LEADER WSL2, isolated MySQL 8.4.13 and Go 1.27.4, base 8b44e68. Production worker reads at most 16 dirty keys in oldest updated_at/cache_key order, groups by first observed owner, and publishes at most four keys per owner transaction. No wait to fill batches, no schema change, no cross-owner write transaction. Expensive compute uses one nonlocking repeatable-read snapshot and one owner clock read per batch. Publication acquires one owner lock, rechecks revision and each locked row identity, validates previous authenticated result, writes only dirty/stale entries, and commits once. Clean/current rows are not rewritten. Missing clock, mismatched owner identity or stale snapshot falls back to original individual RefreshDaily; no expensive multi-key computation under the owner lock. Publication failures roll back the whole batch. Old single-key API unchanged.

## Isolated ABBA

Four encrypted daily projections (64 samples per day, 256 total), 24 cycles per arm; reset dirty state outside timed interval, exact Binlog boundaries per cycle, authenticated result verification after every cycle. Full durability 1/1, ordered commits, no compression.

| Arm | Cycles | Xids | Binlog bytes | Mean ms | P50 ms | P99 ms |
|---|---:|---:|---:|---:|---:|---:|
| A1 | 24 | 96 | 83408 | 109.464312 | 122.132102 | 155.916825 |
| B1 | 24 | 24 | 68064 | 28.632818 | 23.808652 | 64.645730 |
| B2 | 24 | 24 | 68064 | 22.618682 | 22.339920 | 27.478512 |
| A2 | 24 | 96 | 83904 | 64.488715 | 64.759472 | 81.574182 |

Per-arm mean latency 86.976514 -> 25.625750 ms (-70.54%); Xids -75%; Binlog bytes 83656 -> 68064 (-18.64%). Nearest-rank P99 at n=24 is max, not a large-sample tail estimate. Exact Xid boundaries, not direct fsync call counts. Repeated clean refresh produced no Binlog bytes.

## Mixed fixed-arrival ABBA

Eight health workers, 960 offered signed 64-sample health uploads plus 200 SOS, login/profile mix, identical reserve/current/history allocation, 128 KiB cache, native allocation OFF, Redo writer ON, compression OFF, zero group delay, full durability 1/1, Doublewrite ON. Preseed 32 dirty projections (four reporting offsets per owner), two fixed maintenance cycles at scheduleStart+2s and +4s, up to 16 rows each. A runs original single-key refresh loop; B runs actual new refreshDirtyDaily path. No extra hardware stability gate. Verify all 32 encrypted results per arm (64 samples, mean 72, revision positive and <= current); a later health write may advance the owner revision, and read API continues to reject stale projections by revision. Full workload nonce/history and physical file accounting retained.

| Arm | Health accepted | SOS accepted | COMMIT P99 upper ms | SOS P99 ms | Health P99 ms | Health lock P99 ms | Events/s | Daily cycles ms |
|---|---:|---:|---:|---:|---:|---:|---:|---|
| A1 | 956 | 200 | 45.709 | 74.968 | 159.480 | 70.335 | 4932.849 | 439.613, 498.023 |
| B1 | 957 | 200 | 43.652 | 58.183 | 137.321 | 58.701 | 4986.353 | 138.408, 134.465 |
| B2 | 958 | 200 | 30.200 | 54.064 | 119.589 | 56.447 | 4944.108 | 99.554, 117.584 |
| A2 | 947 | 200 | 60.256 | 176.690 | 192.001 | 97.409 | 4851.553 | 171.662, 213.132 |

Arithmetic mean of arm statistics (not pooled percentiles):
- daily_mean_ms: 330.607515 -> 122.502733 (-62.946%).
- commit_p99_upper_ms: 52.982389 -> 36.925550 (-30.306%).
- sos_p99_ms: 125.829154 -> 56.123695 (-55.397%).
- health_p99_ms: 175.740507 -> 128.454959 (-26.906%).
- lock_hold_p99_ms: 83.871903 -> 57.573730 (-31.355%).
- samples_per_second: 4892.200666 -> 4965.230602 (+1.493%).
- binlog_bytes_per_event: 913.602439 -> 913.432155 (-0.019%).
- innodb_data_file_bytes_per_event: 1650.671686 -> 1668.347197 (+1.071%).
- innodb_log_file_bytes_per_event: 1907.213380 -> 1853.570487 (-2.813%).

All four arms passed, 800 SOS accepted, zero health/SOS queue drops, 128 encrypted projections verified. Both B arms outperform both A arms on COMMIT/SOS/health P99 and background cycle mean. Host fluctuation remains; these are observed paired-run differences rather than proof of the entire causal gain. Data file bytes/event +1.071%, not every metric improves. Background batch duration and Xid reduction establish independent path savings. No new production parameter, no natural group-commit scheduler or unrelated health serialization rewrite.

## Correctness and decision

New batch test: corrected sample invalidates stale whole snapshot; injected failure on last sorted publication rolls back all earlier writes; concurrent current clean result retained byte-for-byte; encrypted sample corruption rejected. Worker test: two owners and bounded 4/1/3 groups, eight verified published rows, idle follow-up no dirty rows. Three existing health integration regressions and three existing handler daily regressions pass, plus the new batch/worker regressions and isolated/mixed ABBA. Keep production batching. Full CI and remote push not run. Host rare-tail observation retained. Future work: shorten publication lock with set-based row fetch/update only if semantic and measured benefits, profile remaining health payload encoding/copies, remove unnecessary background writes independently, and prefer natural batching over artificial delay.

Raw evidence: `~/projects/yihe-commit-tail-evidence-20261128/daily-owner-batch-publication-evidence.tar.gz`, SHA256 `b3b71821a078d3a23e0c03b2e8b79320974e85fe772de82bf694f247e5d96165`.
