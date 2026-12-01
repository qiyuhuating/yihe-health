# Set-based daily projection SQL experiment

2026-11-28, LEADER WSL2, base 0968e62, isolated MySQL 8.4.13, Go 1.27.4. Same-owner bounded four-key batch, unchanged 1/1 durability, ordered commits, no compression or artificial group delay. Experimental collection SQL reads keys with one IN query per snapshot/publication; locked row set ordered by key; one CASE update of changed rows only with explicit JSON casts. Cached SQL shapes for cardinalities 1..4. Validate exact key identity, owner revision, previous authenticated result, row identity and affected count. No change to statistics computation, API authorization, transaction count, fallback, or sample writes. Explicit experiment context only: WithExperimentalDailySetSQL, test knob MIXED_DAILY_SET_SQL=1 with MIXED_DAILY_REFRESH=batch. Production default retains previous row-wise publication.

## Isolated ABBA

48 cycles per arm, four encrypted projections each (256 samples per cycle). A previous batch, B set-based batch. Same retained session, Com_select/Com_update counts measured outside resets/verification. Owner hold is client elapsed from LockOwner return until COMMIT/rollback cleanup; excludes lock acquisition and is not exact server lock duration.

| Arm | SELECT | UPDATE | Xids | Binlog bytes | Batch mean ms | Batch P99 ms | Hold mean ms | Hold P99 ms |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| A1 | 672 | 192 | 48 | 135632 | 23.853687 | 28.744054 | 16.469167 | 20.998098 |
| B1 | 384 | 48 | 48 | 115680 | 19.523982 | 39.759984 | 12.879504 | 34.039138 |
| B2 | 384 | 48 | 48 | 115680 | 13.979210 | 17.765339 | 7.301572 | 10.848397 |
| A2 | 672 | 192 | 48 | 136128 | 16.730478 | 20.039990 | 8.748912 | 10.723695 |

Per cycle read/write statements 18 -> 9 (-50%); one Xid unchanged; binlog bytes -14.87%; batch mean 20.292083 -> 16.751596 ms (-17.45%); hold mean 12.609040 -> 10.090538 ms (-19.97%). Mean arm hold P99 increases from 15.860897 to 22.443768 ms; at 48 samples nearest-rank P99 equals maximum. Both hold and batch averages improve, but tail results do not establish consistent improvement.

## Mixed ABBA

A retained binary built in previous round from 0968e62 production path; B same fixture with set SQL enabled by default during experiment build, then restored to opt-in. Binary hashes archived. Both use batch mode with 32 preseeded daily tasks, two maintenance cycles; 960 signed health uploads x64 and 200 SOS per arm plus profile/login workload. Same 8 workers, storage settings as prior round.

| Arm | Health | SOS | COMMIT P99 upper ms | SOS P99 ms | Health P99 ms | Health lock P99 ms | Events/s | Daily cycle ms |
|---|---:|---:|---:|---:|---:|---:|---:|---|
| A1 | 958 | 200 | 18.197 | 29.772 | 74.945 | 27.447 | 5002.904 | 84.377, 77.831 |
| B1 | 959 | 200 | 16.596 | 29.784 | 70.997 | 27.579 | 4895.403 | 60.214, 59.963 |
| B2 | 945 | 200 | 50.119 | 176.872 | 158.271 | 65.896 | 4840.972 | 136.112, 110.259 |
| A2 | 955 | 200 | 26.303 | 48.703 | 107.335 | 45.332 | 4889.118 | 98.943, 104.306 |

Arithmetic mean of arm statistics (not pooled percentiles):
- daily_mean_ms: 91.364251 -> 91.636779 (+0.298%).
- commit_p99_upper_ms: 22.249844 -> 33.357296 (+49.921%).
- sos_p99_ms: 39.237532 -> 103.327865 (+163.339%).
- health_p99_ms: 91.139855 -> 114.634113 (+25.778%).
- lock_hold_p99_ms: 36.389400 -> 46.737538 (+28.437%).
- samples_per_second: 4946.011196 -> 4868.187426 (-1.573%).
- binlog_bytes_per_event: 913.577382 -> 913.521613 (-0.006%).
- innodb_data_file_bytes_per_event: 1646.355422 -> 1636.195234 (-0.617%).
- innodb_log_file_bytes_per_event: 1871.072238 -> 1865.139180 (-0.317%).

All four arms pass; SOS 800/800, zero queue drops, 128 protected projections verified. B2 has material overall tail regression; no concurrent host counters in this experiment, so no causal attribution to host or SQL. Mixed means do not justify default activation. Keep old production behavior and retain opt-in candidate. This rejects overall latency regression, not a single rare maximum. No data durability relaxation.

## Verification

Default and experimental batch tests passed stale snapshot rejection, full rollback after injected final-row failure, clean row non-overwrite, correction and tamper rejection. Mixed CASE tests preserve JSON object, JSON null, SQL NULL and protected cipher; existing three health regressions passed. Handler regression initially inherited YIHE_REQUIRE_SIGNED_DEVICE=1 from signed workload and returned HTTP 401 for unsigned fixture; original failure retained, rerun in intended environment passes both handler regressions. Final health and handlers unit suites passed, without DSN. No full CI, no push. No other background task, health encoding or natural Group Commit production change. Future: isolate read-only set fetch from CASE update, test lock acquisition separately, and profile remaining health JSON/authentication allocation costs.

Raw evidence: `~/projects/yihe-commit-tail-evidence-20261128/daily-set-sql-experiment-evidence.tar.gz`, SHA256 `9dbe1c4ec883fba2bbdb2c5f79c5ed87900421a5c79dbfe82cbbe6c1d2776fa8`.
