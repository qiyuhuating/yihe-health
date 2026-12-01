# Health upload preparation arena and experience profile

2026-11-28, LEADER WSL2, Go 1.27.4, isolated MySQL 8.4.13. Base a8ae499. Production code appends canonical JSON into request-local chunks, initially up to 32 KiB, with capacity-limited spans; a chunk larger than 64 KiB is not reused for subsequent samples. Growth can copy an existing prefix; prior spans remain owned and valid. Single sample keeps the ordinary encoder. Uncommon samples use encoding/json fallback with unchanged bytes. No global pool or unsafe alias, no schema or encryption changes.

## CPU and allocation profiles

128-sample preparation: full allocation profiling shows prepareBatch 56.06% and marshalSampleFast 43.75% of allocated bytes. CPU profiling with full allocation instrumentation is distorted by stack unwinding; separate normal CPU run shows prepareBatch cumulative 52.04%, marshalSampleFast cumulative 27.10%. The measured scope is preparation microbenchmark, not all backend work.

## Preparation microbenchmark ABBA

Two arms per mode per version, GOMAXPROCS=8, 200ms per subbenchmark. Arithmetic mean of arms.

| Workload | Old ns/op | Candidate ns/op | Old B/op | Candidate B/op | Old allocs/op | Candidate allocs/op |
|---|---:|---:|---:|---:|---:|---:|
| instant/1 | 334.950 | 308.250 | 584.0 | 584.0 | 3 | 3 |
| interval/1 | 378.700 | 373.050 | 584.0 | 584.0 | 3 | 3 |
| instant/128 | 35085.500 | 32902.500 | 74752.0 | 74752.5 | 130 | 3 |
| interval/128 | 37948.000 | 36558.000 | 74752.0 | 74752.0 | 130 | 3 |
| instant/200 | 57624.500 | 51326.000 | 118529.0 | 112384.0 | 202 | 4 |
| interval/200 | 62290.000 | 58871.000 | 118528.0 | 110336.0 | 202 | 4 |

128-record allocations -97.69%, bytes effectively unchanged; 200-record allocations -98.02%, bytes -5.18% to -6.91%. No claim of equivalent RSS or GC-pause reduction.

## Mixed fixed-arrival ABBA

Baseline built via exact HEAD source overlay for only store.go and sample_fast.go; candidate same source except arena. Hashes retained. 960 signed 64-sample health uploads, 200 SOS, login/profile mix, 32 dirty daily projections, two maintenance cycles, eight workers, reserve configuration, 128 KiB Binlog cache, full 1/1 durability, ordered commits, no artificial delay or compression.

| Arm | Health accepted | SOS accepted | COMMIT upper P99 ms | SOS P99 ms | Health P99 ms | Samples/s | Daily cycles ms |
|---|---:|---:|---:|---:|---:|---:|---|
| A1 | 957 | 200 | 18.197 | 28.438 | 69.852 | 4944.803 | 70.275, 73.287 |
| B1 | 956 | 200 | 18.197 | 32.190 | 77.827 | 4966.668 | 88.708, 86.461 |
| B2 | 958 | 200 | 19.953 | 40.019 | 93.909 | 4934.112 | 79.474, 74.831 |
| A2 | 958 | 200 | 31.623 | 45.702 | 108.003 | 4933.387 | 91.535, 93.027 |

Mean of arm metrics (not pooled percentiles):
- daily_mean_ms: 82.030670 -> 82.368368 (+0.412%).
- commit_p99_upper_ms: 24.909893 -> 19.074816 (-23.425%).
- sos_p99_ms: 37.070231 -> 36.104560 (-2.605%).
- health_p99_ms: 88.927390 -> 85.868209 (-3.440%).
- samples_per_second: 4939.094792 -> 4950.390338 (+0.229%).
- lock_hold_p99_ms: 39.612715 -> 30.635562 (-22.662%).
- binlog_bytes_per_event: 913.549795 -> 913.629769 (+0.009%).

Four arms pass, 800/800 SOS, zero queue drops, 128 encrypted projections checked. Candidate P99 means improve but not both B arms beat the best A. Host variability remains. Retain production arena due to deterministic allocation-count savings and no overall observed mixed-workload regression; no proof of causal COMMIT gain.

## Additional mixed CPU/allocation sample

One additional profiled candidate run (not included in ABBA), full fixture/setup/traffic/drain, default allocation sampling. Go test process only, not MySQL server or Windows. CPU flat: blowfish.encryptBlock 24.25%, Syscall6 18.57%, futex 18.40%; bcrypt includes login and test setup, do not reduce password cost based on this profile. mysqlStmt.writeExecutePacket cumulative 8.10%. Alloc-space sampled 776.57 MB across process lifetime: database/sql.convertAssignRows 54.53 MB (7.02%), driverArgsConnLocked 52.61 MB (6.77%), mysql.namedValueToValue 19.23 MB (2.48%), together 16.27% flat; borrowHistoryBuffer 37.23 MB (4.79%), prepareBatch 34.61 MB (4.46%), openEnvelope string 16.50 MB (2.13%). These include fixture and HTTP client workload, not production request-only allocation attribution. Next isolate actual scan/argument conversion call sites, avoid driver fork without evidence; investigate bounded history buffer reuse and redundant client/server JSON parsing. No changes to driver, auth cost, decode, postcommit projection, background or Group Commit this round.

## Correctness and delivery

Health and handler unit suites pass, canonical chunk test covers 200 samples, large metadata, Unicode escapes, deletion and capacity-limited spans; all mixed arms and separate profiled run pass. Test-source transport initially corrupted literal Unicode; corrected with ASCII Go escapes and reran. No desktop GUI measurement, full CI, or remote push. MySQL settings restored and owned instance stopped. Rare-tail reporting unchanged.

Raw evidence: `~/projects/yihe-commit-tail-evidence-20261128/health-preparation-arena-profile-evidence.tar.gz`, SHA256 `9f685c2932d793dad6210fbed6d6884b268f252ded4656f5b277753a93d9c570`.
