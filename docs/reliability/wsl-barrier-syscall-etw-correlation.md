# MySQL syscall UTC anchors for Windows durable-barrier correlation

2026-11-28, LEADER WSL2, PowerShell 7/Shellway, base 0c64b86. MySQL 8.4.13, Go 1.27.4, isolated retained fixture only. Same storage candidate: 8/64 MiB pre-reservation, 8/16 MiB extent growth, native allocation OFF, 128 KiB cache, dedicated Redo writer ON, compression OFF, zero commit delay, ordered commits, full durability 1/1, Doublewrite ON. No application concurrency change or production deployment.

## Host inventory and blockers

Windows NVMe CT1000P3PSSD8, one physical disk (disk 0), C and D partitions. Ubuntu-24.04 VHDX at D:/WSL/Ubuntu-24.04/ext4.vhdx. High performance power scheme. Disk reported Healthy, but Get-StorageReliabilityCounter returns MI RESULT 2; no detailed health/temperature/flush maximum obtained. Seven-day selected System disk/stor/NTFS/volmgr/NVMe error-event query returns no matches; this is not an exhaustive storage fault diagnosis. WSL ext4 sdd write cache write back, scheduler none, FUA 0. No second physical device to isolate I/O. Remote account remains non-admin; earlier WPR start denied 0x80070005, no active WPR session, no ETL collected. No system settings changed.

## Guest trace procedure

Use private strace 6.8 unpacked into isolated root, trace only new child mysqld, never attach existing server. strace -ff -ttt -T -yy -e trace=fsync,fdatasync, per-OS-thread logs with syscall UTC and duration and file identity. Initial trial failed before traffic because fixture client tools were not on PATH; corrected, server shut down cleanly. Original unfiltered diagnostic and filtered --seccomp-bpf diagnostic both pass workload accounting; neither is a stable performance ABBA. Filtered tracer stderr empty. Both isolated servers stopped.

Add UTC nanosecond brackets around P_S wait history reset/freeze. Match successful syscall candidates by stable THREAD_ID/OS TID and same filename and order inside strict wall window. Reject count-mismatched groups including renamed redo files; no guessed identity. Fit robust affine clock transform with half-second median buckets, Theil-Sen slope; residual remains diagnostic, not sub-millisecond proof. Original P_S clock origins and scale cannot be assumed equal to UTC. Direct strace timestamps are future ETW anchors; do not subtract P_S and host clocks uncalibrated. Syscall elapsed includes ptrace overhead and scheduling.

| Diagnostic | Ordinary tracing | Seccomp-BPF filtered |
|---|---:|---:|
| Health accepted | 610 | 959 |
| Health rejected | 332 | 1 |
| Health queue drops | 18 | 0 |
| SOS accepted | 137 | 200 |
| SOS drops | 63 | 0 |
| Durable history | 39040 | 61376 |
| Wait history | 193364/1000000 | 352874/1000000 |
| Statement history | 21069/100000 | 56890/100000 |
| paired_candidates | 1776 | 4905 |
| rejected_waits | 19 | 31 |
| rejected_syscalls | 19 | 31 |
| unknown_thread_waits | 0 | 0 |
| clock_scale | 0.9926278668430941 | 1.0069780602145857 |
| clock_anchor_count | 26 | 25 |
| Clock residual p50_ms | 10.834 | 0.723 |
| Clock residual p99_ms | 35.912 | 3.218 |
| Clock residual max_ms | 37.726 | 3.879 |
| redo syscall count | 1391.000 | 3722.000 |
| redo syscall p50_ms | 5.942 | 2.528 |
| redo syscall p99_ms | 29.859 | 5.420 |
| redo syscall max_ms | 41.590 | 67.904 |
| binlog syscall count | 385.000 | 1183.000 |
| binlog syscall p50_ms | 9.086 | 3.274 |
| binlog syscall p99_ms | 33.440 | 6.855 |
| binlog syscall max_ms | 37.346 | 9.201 |

Unfiltered diagnostic fails SOS gate; filtered succeeds. Both are separately run, not stable host paired comparisons, so lower tail not attributable solely to filtering. Filtered clock residual P99 3.218 ms, maximum 3.879 ms; not exact event-level host attribution. In particular prior 369 ms Windows native long-tail remains unassigned. Redo actual syscall maximum 67.904 ms in filtered window. No definitive host/WSL contribution split.

## Administrator capture

scripts/reliability/capture-windows-barrier-etw.ps1 is syntax-checked under PS7 but administrator execution remains unverified. It checks elevation and WPR idle state, measures before/after host-bracketed guest UTC anchors, starts DiskIO/FileIO in memory mode (no ETL writes during workload), runs bounded filtered guest workload, stops only its started WPR session, writes ETL and window metadata. Memory-mode can lose events; inspect trace coverage and lost-event counts before correlating. The ETL may contain host file/process metadata; keep local. Microsoft WPR command reference: https://learn.microsoft.com/en-us/windows-hardware/test/wpt/wpr-command-line-options . A user must launch an administrator PowerShell 7 session; no UAC bypass.

Next use ETW request identifiers/paths and timestamps to distinguish VHDX file flush, Windows disk request/service duration and completion/wakeup delay. If ETW cannot expose a complete request chain, retain unmatched/ambiguous records. A/A stability still unproven; no Zstd level or Group Commit changes this round. Full CI not run; no remote push.

Raw evidence: `~/projects/yihe-commit-tail-evidence-20261128/barrier-syscall-etw-correlation-evidence.tar.gz`, SHA256 `dd1461e4553072f98b090e1b030b44da13d4c403bbc6c4cbed38cc20dcc15a6d`. Relevant Go package tests passed; analyzer rerun matched recorded JSON byte-for-byte; shell and PowerShell syntax checks passed.
