# Micro-group commit and workload storage observation

2026-11-28. LEADER WSL2, MySQL 8.4.13, Go 1.27.4. Isolated fixture; maintenance capacity reserve, 128 KiB Binlog cache, dedicated Redo writer, compression OFF, full 1/1 durability and ordered commits. Four native detailed ABBA arms, 960 offered signed health uploads and 200 SOS per arm. A zero delay, B 25 us delay with no-delay count 4. Compare observed physical Binlog sync calls per 1000 Xid boundaries, not an inferred internal queue batch. No production setting changes.

## Results

| Arm | Health success | SOS success | Xids | Binlog syncs | Syncs per 1000 | COMMIT P99 ms | COMMIT P99.9 ms | SOS P99 ms |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| A1 | 958 | 200 | 1278 | 1050 | 821.596 | 42.500 | 52.152 | 70.019 |
| B1 | 957 | 200 | 1273 | 941 | 739.199 | 43.121 | 54.223 | 77.956 |
| B2 | 959 | 200 | 1291 | 1132 | 876.840 | 18.429 | 109.769 | 74.227 |
| A2 | 960 | 200 | 1296 | 1292 | 996.914 | 11.300 | 17.488 | 29.038 |

All 5138 observed Xids assigned to write-parent spans, full file append-byte accounting. All arms PASS the fixture and have no client queue drops. Means of arm metrics A to B: syncs/1000 Xids 909.255 to 808.019 (-11.13%); COMMIT P99 26.900 to 30.775 (+14.41%); P99.9 34.820 to 81.996 (+135.48%); SOS P99 49.528 to 76.092 (+53.63%); health P99 94.417 to 111.549 (+18.14%); throughput 4945.068 to 4961.849 events/s (+0.34%). Native classification observed 4886 COMMIT statements, 3 over 100 ms in B2, zero over 1 s, none over 100 ms in A. Sample insufficient to establish a one-per-million risk bound. The host baseline varied materially, so do not attribute all observed differences to the 25 us delay. Reject default activation because latency evidence is unfavorable, not because of a single maximum. Retain opt-in experiment.

## Continuous bounded observation

Read-only guest sampling at about 250 ms, buffered until workload completion. Verify process identity and monotonic timestamps, preserve /proc process write counters separately from block-device sectors; they are not interchangeable. Host snapshots at about two seconds include raw physical-disk write counters and top process logical I/O deltas, not physical per-process write attribution. No ETW or administrative privileges. Both collectors bounded, not a permanent monitoring daemon. Sampling started after A1 began (guest coverage zero for A1, partial B1); do not claim complete coverage of the entire ABBA.

| Arm | Guest coverage s | Guest Flush count | Mean Flush ms | High windows |
|---|---:|---:|---:|---:|
| A1 | 0 | 0 | unavailable | unavailable |
| B1 | 14.038 | 6186 | 1.873 | 10 |
| B2 | 18.293 | 12207 | 0.861 | 0 |
| A2 | 19.792 | 12543 | 0.881 | 0 |

212 guest samples, 54 valid host intervals, no invalid deltas. High window means >=10 completed Flush and interval mean >2 ms (operational diagnostic threshold, not device specification). B1 ten windows contain 1108 Flush operations; this is not the count of individual slow Flush operations. Three host intervals overlap these windows, two have mean ordinary write latency >0.5 ms, sampled queue zero; physical write deltas approximately 117, 115 and 121 MB. Visible logical process write activity is not enough to establish a specific competing process or distinguish its physical I/O from WSL writeback. Do not subtract layer means or claim SSD firmware attribution. No background processes stopped.

## Revised policy

Historical 54 VHDMP summaries report 2287232 Flush operations, 663 >16 ms, 51 >64 ms, 31 >128 ms, 27 >256 ms, 20 >512 ms, 9 >1000 ms (3.935 ppm). Sums over available summaries, not a guaranteed complete independent population. A rare latency outlier becomes a warning, not a hard failure. Separate workload acceptance from comparison eligibility; repeated A/A spread remains a warning that causal comparison is unreliable, not a prohibition on conducting further experiments. A short probe's P99 still measures current bulk stability; maximum >64 ms is diagnostic. One-second historical target 1 ppm is an explicit provisional reporting threshold, not an established SLA. Replaying the prior gate gives workload integrity pass=true and comparison eligible=false. Do not relax transaction atomicity, data correctness, durability, authorization or SOS accounting. No claim of one-per-million error probability. Next candidates should remove unnecessary transaction boundaries or combine safely compatible operations without intentionally delaying SOS; do not repeatedly tune hardware parameters without evidence.

## Verification

Go health/handlers suites, three focused Python suites, actual four-arm native run, and byte-for-byte observation summary replay passed. Host script source matches the read-only interactive collection; standalone invocation is not verified under existing script execution policy. No full CI or push. Original evidence is retained locally.

Raw evidence: `~/projects/yihe-commit-tail-evidence-20261128/microgroup-storage-observation-evidence.tar.gz`, SHA256 `1b3e278bb3472c6942e3512936555c3a6a61504e5c1251a48076e5a85abce318`.
