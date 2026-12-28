# Native Redo and Binlog stability screening

Cumulative baseline 1ef0367, Windows amd64, Ryzen AI 9 H 365, Go 1.27.4, GOMAXPROCS=8, isolated native MySQL 8.4.13 loopback port 33490, 256 MiB redo and buffer pool, write-ahead size 8192, 32 KiB binlog cache, log writer threads ON, full 1/1 durability, ordered commits and Doublewrite ON. All four arms use the same source and settings, default history format, grouping OFF, SOS priority, warm latest, eight fixed-rate health producers (960 offered uploads of 64 events), 200 SOS and real auth/profile workload. Dirty-page threshold 90%, low-water mark zero after initial drain. Native parent tracing enabled in every arm; statement ring 300000, wait ring 1000000. No production data or configuration changes.

## Actual repeated A/A

| Arm | COMMIT exact P99 ms | Redo sync P99 ms | Binlog sync P99 ms | SOS P99 ms | Health P99 ms | Health accepted | SOS accepted |
|---|---:|---:|---:|---:|---:|---:|---:|
| A1 | 15.4394 | 1.9708 | 2.2581 | 9.5753 | 31.6407 | 960 | 200 |
| A2 | 16.0033 | 1.9381 | 1.8919 | 18.4610 | 22.6514 | 958 | 200 |
| A3 | 23.1329 | 5.7397 | 6.2435 | 33.6643 | 132.6474 | 959 | 200 |
| A4 | 20.8301 | 5.4949 | 5.2528 | 47.2997 | 63.5487 | 956 | 200 |

All workload accounting passed, zero client queue drops, 3833/3840 health uploads and 800/800 SOS succeeded. 4867 COMMIT statements matched native parent waits. Ring coverage valid in all trials. Same-settings max/min P99 ratios: COMMIT 1.4983, Redo sync 2.9616, Binlog sync 3.3001, SOS 4.94. Redo P50 0.926/0.927/1.897/1.843 ms. Binlog P50 0.939/0.947/1.903/1.860 ms. The roughly doubled sync medians in A3/A4 occur without changing application or MySQL concurrency. This is storage-path association, not physical disk attribution. Longest background Redo syncs 24.195/31.024/23.315/27.579 ms; no observed background page I/O overlaps these individual longest waits. Tail parent coordination overlaps background Redo by mean 2.048/3.197/7.129/0.936 ms across the 13 slowest COMMITs in each arm; not causal membership proof.

## Adjacent private-file probes

Before and after each whole test invocation, use a private initialized 8 MiB file on the same D: filesystem. 256 sequential 8 KiB writes, FileStream.Flush(true) after each, elapsed managed call time measured by Stopwatch. The exact gap between probes and the timed traffic window is not recorded; fixture setup and export intervene. No assertion of strict temporal adjacency or device isolation.

| Arm | Pre P99 ms | Post P99 ms | Pre max ms | Post max ms |
|---|---:|---:|---:|---:|
| A1 | 1.0140 | 1.5952 | 2.2129 | 4.6050 |
| A2 | 1.7381 | 1.6883 | 2.5204 | 2.5521 |
| A3 | 1.2391 | 3.4600 | 1.9372 | 5.3412 |
| A4 | 3.5910 | 4.3146 | 5.3320 | 5.6076 |

All probe tails within 12 ms P99 and 64 ms maximum; short private-file probes cannot certify mixed-load stability.

## Native screening

Extend existing check-storage-stability.py with --native rather than adding a parallel gate. Reuse explicit experimental thresholds (max/min ratio <=1.5, probe samples 256, P99 <=12 ms, maximum <=64 ms, reject fraction <=5%, no queue drops) and SOS P99 <=50 ms. For Windows native evidence require both Redo and Binlog P99 ratios in addition to COMMIT. Verify raw probe sample counts and recomputed percentile/max, workload accounting, trace ring coverage and complete COMMIT parent coverage. All these are necessary screening conditions, not full benchmark eligibility; identical server settings, exact probe adjacency and host isolation need separate verification. --require-pass exits 2 on a failed native screen; WSL mode unchanged. Real screen rejected both Redo and Binlog stability ratios, strict exit 2 verified. 49 reliability script tests pass.

The current native comparison therefore does not justify testing/promoting foreground Redo or new group-commit configuration as a performance improvement. Foreground Redo previously failed WSL acceptance. Keep dedicated writers ON and preserve full durability and ordered commits. No production performance gain claimed. Remote account confirmed non-administrator; native Windows storage ETW not captured and no escalation attempted. Actual disk request/service vs scheduler completion remains unresolved. Next use administrator-authorized native ETW or a physically independent stable test host; only then repeat controlled writer mode ABBA. Native trace analysis remains MySQL-observed event time, not SSD/NAND or kernel completion.

Reproduction: archived experiment.ps1 uses exclusive disposable server, initial configuration verified, four A/A trials, native trace flags from native-commit-barrier-pressure-20261203.md with MIXED_FLUSH_PRESSURE=baseline. Run python scripts/reliability/check-storage-stability.py <evidence-dir> --native --require-pass. Archive on LEADER D:/Projects/yihe-continuous-evidence-20261203/native-redo-aa-1ef0367.zip, 4,097,309 bytes, SHA256 63b45eba43e2c513960568b76e5f9ce84cb01c393b1f5d062b34b279362ead7a. ZIP integrity verified, raw traces and probe samples retained locally. Current CI at 1ef0367 was still running when checked initially; new commit needs its own validation.
