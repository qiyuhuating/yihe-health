# Windows native COMMIT coordination and page-write pressure

Baseline 6bebc82 (PR #42). Windows amd64, AMD Ryzen AI 9 H 365, Go 1.27.4, GOMAXPROCS=8, disposable native MySQL 8.4.13 loopback port 33489, 256 MiB buffer pool/redo capacity, 32 KiB binlog cache, durable Redo/Binlog settings 1/1, ordered commits and Doublewrite ON. Fixed arrivals, eight health producers offering 960 uploads of 64 samples, 200 SOS and real auth/profile workload per arm; warm latest, early device lock, grouping off, SOS priority on. No production data/settings changed.

## Capture correction and attribution

The physical-accounting fixture deliberately rejects concurrent trace/pressure experiments; use traffic-window tracing, not complete post-drain physical write accounting, in this series. An initial trace was rejected: 100,000/100,000 statement history ring, start marker overwritten. Restart isolated server with 300,000 statement and 1,000,000 wait entries. Check occupancy before marker lookup. Four valid arms captured 147,297–158,480 statements and 200,561–214,409 waits, without ring saturation.

Opt-in MIXED_PS_PARENT_TRACE adds only MYSQL_BIN_LOG mutex/condition instruments to the existing four file instruments; both arms have identical instrumentation. Export native thread and event IDs, parent ID/type, thread type at export, no SQL text or payload. Match exact STATEMENT parent or captured WAIT ancestry, reject missing/duplicate IDs and cycles; unresolved parent events remain separate. Do not compare statement and wait timer origins. All 4,850 captured COMMITs and all 52 tail COMMITs have matched waits. Background waits lacking a captured parent are not assigned to a foreground statement. Union observed waits inside wait clock only. Report independent same-wait-clock intersections with observed background Redo, Binlog sync and background data/Doublewrite operations. These overlap categories are not additive, not proof of blocking or causal queue membership. Thread type is based on the frozen export snapshot; data-file instrument may include undo files. Capture is bounded by reset/freeze, not a host kernel trace.

## ABBA dirty-page pressure

Drain to <=64 dirty pages before traffic, initial 1/0/0/0 actual pages, max dirty threshold 90% for A and 1% for B; low-water mark 0, restore original thresholds after each test. Trace enabled in all arms. Native file events measure MySQL-observed I/O operations, not SSD media completion; tracing adds overhead. Data/Doublewrite bytes are from captured writes during the reset/freeze window, not complete physical write accounting including deferred dirty pages.

| Arm | Health OK/rejected/dropped | SOS OK/dropped | COMMIT exact P99 ms | SOS P99 ms | Health P99 ms | Redo sync P99 ms | Binlog sync P99 ms |
|---|---|---|---:|---:|---:|---:|---:|
| A1 | 958/2/0 | 200/0 | 20.7367 | 27.1707 | 33.9503 | 4.7568 | 4.7992 |
| B1 | 958/2/0 | 200/0 | 24.1772 | 52.2561 | 91.9989 | 6.8625 | 6.7891 |
| B2 | 949/5/6 | 199/1 | 66.2147 | 447.4978 | 459.2270 | 9.1099 | 8.5312 |
| A2 | 958/2/0 | 200/0 | 18.6318 | 25.4122 | 98.8659 | 4.1968 | 5.1787 |

| Arm | Data write MB | Doublewrite MB | Redo sync overlapping background page I/O / count | Binlog sync overlapping background page I/O / count |
|---|---:|---:|---|---|
| A1 | 138.297 | 71.467 | 88/3270 | 34/1260 |
| B1 | 217.121 | 150.290 | 219/3015 | 78/1202 |
| B2 | 218.956 | 156.320 | 220/2851 | 76/1161 |
| A2 | 147.685 | 80.855 | 88/3381 | 28/1250 |

Means of per-arm counts/percentiles, not pooled: data write MB 142.991 -> 218.038 (+52.5%), Doublewrite 76.161 -> 153.305 (+101.3%), COMMIT P99 19.684 -> 45.196 ms (+129.6%). Both B COMMIT P99 values exceed both A. Both B SOS exceed 50 ms, with one client queue drop in B2. All admitted successful requests were checked by the existing durable fixture; do not describe 799/800 as an acknowledged transaction loss. Repeated pressure experiment supports interference under aggressive flush settings but host variation remains substantial. Longer syncs are also more likely to overlap other events; overlap-conditioned distributions alone are not causal evidence. Do not enable aggressive flushing.

## Tail parent-event diagnosis

Each arm's slowest 13 COMMITs (nearest-rank P99 and above). All values below are means in milliseconds across those 13 statements; independent categories can overlap, do not sum them or subtract unlike timer domains.

| Arm | Wall | Matched wait union | Direct log sync union | Binlog coordination union | Coordination overlapping background Redo | Coordination overlapping background page I/O |
|---|---:|---:|---:|---:|---:|---:|
| A1 | 25.552 | 11.500 | 4.415 | 6.856 | 4.803 | 4.080 |
| B1 | 27.242 | 15.041 | 3.177 | 11.737 | 9.791 | 7.685 |
| B2 | 241.157 | 209.059 | 2.450 | 205.459 | 190.996 | 17.339 |
| A2 | 23.727 | 12.075 | 2.560 | 9.433 | 7.675 | 5.593 |

B2 slow COMMIT parent waits: COND_done total 2245.847 ms, LOCK_log 425.106 ms, direct binlog.sync 31.853 ms. The longest observed background Redo sync lasted 355.772 ms, with no observed background page I/O overlap. Nine distinct COMMIT parents had coordination waits overlapping that sync; statement elapsed ms: 18.961, 31.090, 309.246, 317.964, 329.782, 342.231, 367.217, 376.329, 380.645. All seven >300 ms are measured, not inferred from cross-clock subtraction. This strongly motivates investigating native storage flush/scheduling stalls and propagation through MySQL coordination rather than further shrinking application admission. It does not prove exact group-commit membership, physical device queue or which OS/storage component caused the sync stall. No fresh page-offset trace, host ETW or physical-device fault diagnosis. Existing documented administrator-access blocker remains unverified this round. No production tuning or stable COMMIT gain claimed.

## Reproduction and gates

Exclusive disposable MySQL only. Startup history capacities above; TEST_MYSQL_DSN, RUN_MIXED_SOS_AB=1, MIXED_FIXED_ARRIVALS=1, MIXED_SOS_AUTH=1, MIXED_SOS_WORKERS=8, YIHE_SOS_PRIORITY=1, MIXED_SOS_WARM_LATEST=1, MIXED_PS_FILE_MODE=1, MIXED_PS_PARENT_TRACE=1, MIXED_TRACE_SYNC=1, YIHE_HEALTH_GROUP=0, HEALTH_LATE_DEVICE_LOCK=0. Do not set MIXED_PHYSICAL_WRITE=1. Toggle MIXED_FLUSH_PRESSURE=baseline/eager and use a new MIXED_PS_FILE_TRACE path per arm. Run go test ./internal/handlers -run '^TestMixedSOSLatencyAB$' -count=1 -v. Analyze each JSONL with scripts/reliability/analyze-ps-file-trace.py. Four real MySQL workload gates passed; one rejected setup and one capacity-overflow capture excluded. Final Windows Go handler package test (without DSN, integration cases skip), vet, 48 reliability script tests, module/API boundaries and diff check passed. Prior 6bebc82 remote Core CI and Security gate completed successfully, HarmonyOS SDK job skipped by scope; new diagnostic commit needs its own CI.

Raw synthetic trace/log/summary archive on LEADER: D:/Projects/yihe-continuous-evidence-20261203/native-barrier-pressure-6bebc82.zip, 4,199,231 bytes, SHA256 7934290cf7eac91591f463d5be2d9d4f4d5ed1c8cb629b06ee8f123ebdafcef8. Archive integrity verified; raw payloads excluded from trace, no production data. Retain evidence outside worktree, delete only temporary scripts and isolated database after clean shutdown.
