# Host durable-storage experiment eligibility gate

2026-11-28, LEADER WSL2, base e9add6a. Read-only Windows VHDMP Event 300 collection (ordinary PowerShell 7 account), MySQL 8.4.13 private Unix-socket instance, Go 1.27.4 existing compiled fixture. All four A/A arms same original signed workload: 960 offered 64-sample uploads, 200 SOS, 8 workers, maintenance reserve 8/64 MiB with 8/16 MiB growth, native allocation, 128 KiB cache, writer ON, compression OFF, zero delay, 1/1 ordered durability and Doublewrite ON. No production changes.

## Gate contract

Require recent prior VHD-specific Event 300 (age <=7200 s, >=512 samples, validated counts and bucket durations), 4 complete same-config A/A arms, warm private-file serial probes immediately before/after each (<=10 s gap, 256 calls per lane, 10 MiB writes per probe), P99 <=12 ms and maximum <=64 ms, zero client queue drops, <=5% health rejection, both COMMIT histogram upper-P99 and guest block-device mean Flush max/min ratios <=1.5. Thresholds are experiment policy selected for this work, not vendor specifications. History >256 ms is a warning, not immediate disqualification; a prior hourly histogram cannot certify a live test. Refresh post-run history; distinguish no new overlapping summary from actual observation. Host raw write counters optional context, never equate to Flush latency. Counter negative delta invalidates the interval (no guessed rollover correction); fully contained valid intervals only. Strict mode exits 2 when ineligible, malformed/incomplete evidence raises error. Preserve rejected results instead of cherry-picking. No admission gate in production. This is A/A eligibility, not a complete ABBA candidate acceptance system.

## Real evaluation

| Arm | Health accepted | SOS accepted | COMMIT P99 upper ms | SOS P99 ms | Guest mean Flush ms | Max lane pre P99 ms | Max lane post P99 ms | Host write mean ms |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| A1 | 959 | 200 | 52.481 | 80.520 | 1.969 | 5.497 | 4.529 | 0.411 |
| A2 | 958 | 200 | 18.197 | 31.669 | 0.893 | 4.833 | 3.541 | 0.125 |
| A3 | 957 | 200 | 18.197 | 31.963 | 0.871 | 3.058 | 2.788 | 0.124 |
| A4 | 959 | 200 | 57.544 | 83.999 | 1.895 | 2.816 | 11.057 | 0.478 |

All eight probes pass, all business workload and durability-accounting tests PASS, all SOS 200/200, no queue drops. A/A COMMIT ratio 3.1623, guest Flush mean ratio 2.2617: REJECT as unstable. Strict exit 2 independently verified, identical JSON on replay. Historical warning latest record 140623, age 565.706 s at A1 start, 452139 Flush requests, average 1.405087 ms, P99 upper bucket 16 ms, 3 above 256 ms including singleton 1057.5687 ms. No new overlapping event post-run; this does not establish absence of outliers. 100 Windows host raw snapshots, one invalid write-ticks negative delta (-4293371587) at 13:54:49.7149537 UTC, excluded only from auxiliary summaries. Valid fully contained interval coverage seconds A1 11.448/24.49, A2 18.621/19.87, A3 18.615/19.63, A4 19.712/20.39. Host ordinary write mean and guest Flush mean increase in slow arms, but no per-request causal attribution. Guest disk counters include fixture/setup/drain, not exclusively traffic. Short isolated probes cannot reproduce full mixed-load physical competition.

## Layer resolution and follow-up

Already measured: guest MySQL syscalls (prior filtered trace), guest block-device aggregate Flush time, host VHDMP hourly histogram including singleton durations, host aggregate ordinary write counters, Windows native Flush(true) probe. These are distinct intervals and potentially overlapping costs. Cannot subtract unpaired percentiles to obtain NTFS, VHDX, Storport or SSD internal times. No event-level ETW or NVMe controller per-request timing without additional accessible telemetry; firmware internal phases may remain invisible even with ETW. No independently verified second device. Next use the gate on repeated matched baselines, and run a candidate only once current-window eligibility passes; record exact pre/post controls and retain all failed trials. Do not reduce durability, change security settings, or infer stable environment from a single probe.

Raw evidence: `~/projects/yihe-commit-tail-evidence-20261128/storage-stability-gate-evidence.tar.gz`, SHA256 `f9f1461b8b49d5e7fbfb34d136b06589b400f8ce977ac1b4fa33f0572b366912`. Two focused regression tests pass.
