# Durable barrier stability and Windows native control

2026-11-28, LEADER WSL2 via Shellway / PowerShell 7, base 26975de. MySQL 8.4.13, Go 1.27.4, identical previously validated storage candidate (8/64 MiB reservation, 8/16 MiB growth, native allocation OFF, binlog cache 128 KiB), original encrypted TEXT history, no application grouping, eight health workers, Redo writer ON, compression OFF, zero group delay, ordered commits, sync_binlog=1, innodb_flush_log_at_trx_commit=1, Doublewrite ON. Four repeated A/A runs using same existing compiled test binary; 960 offered signed health uploads of 64 samples and 200 SOS each plus login/profile. Identical logical fixture restored, full dirty-page drain, no concurrent compile or probe. No claim of host isolation.

## A/A variation

| Arm | COMMIT P99 upper ms | SOS P99 ms | Health P99 ms | Health successes | SOS successes | Guest flush count | Guest mean flush ms | Host mean write ms | Host full intervals |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| A1 | 50.119 | 82.911 | 179.151 | 959 | 200 | 8271 | 1.954 | 0.593 | 9 |
| A2 | 109.648 | 210.690 | 264.035 | 908 | 200 | 7365 | 2.298 | 0.764 | 21 |
| A3 | 18.197 | 38.840 | 95.798 | 959 | 200 | 12800 | 1.062 | 0.164 | 20 |
| A4 | 10.471 | 24.590 | 58.873 | 954 | 200 | 12773 | 0.865 | 0.141 | 17 |

All arms SOS 200/200, workload and durable-history accounting pass. Extreme COMMIT ratio 10.47x despite identical config. Guest device sdd is ext4 root virtual block device; Linux stat fields 16/17 count completed flushes and milliseconds spent flushing, not individual durations. Guest counter interval includes fixture setup, load and drain, and all other activity on device. Host counters from Win32_PerfRawData_PerfDisk_PhysicalDisk _Total, 80 snapshots, 136635 writes, 2965188608 bytes, weighted write mean 0.316019 ms, max interval mean 2.641232 ms, max sampled queue 2. Host samples started partway through A1; above only fully contained sampling intervals, not necessarily traffic-only. Guest flush mean and host average write time have same ordering as COMMIT upper P99 across these four observations. Association only, not proof of attribution. No stable host baseline established.

## Controlled fsync probe

Separate private files only, after A/A, each 8 MiB preallocated, random 8 KiB Redo-like and 32 KiB Binlog-like writes, 512 per lane per arm; exactly 20 MiB and 1024 fsync calls per arm. Serial/concurrent/concurrent/serial, with two synchronized threads in concurrent mode. Cold arm posix_fallocate leaves unwritten extents; warm arm explicitly initializes every byte and syncs before timing. Neither probe is MySQL or O_DIRECT; timings are userspace fsync elapsed. All private probe files deleted by scoped finally. Means below are arithmetic means of arm percentiles.

| State | Lane | Serial P99 ms | Concurrent P99 ms | Change |
|---|---|---:|---:|---:|
| barrier-probe | redo | 5.932 | 10.197 | +71.88% |
| barrier-probe | binlog | 5.383 | 9.070 | +68.51% |

barrier-probe: wall serial 3585.909 ms, concurrent 2949.874 ms.

| barrier-warm | redo | 5.843 | 5.637 | -3.52% |
| barrier-warm | binlog | 5.850 | 5.667 | -3.13% |

barrier-warm: wall serial 4359.511 ms, concurrent 2028.815 ms.

Cold parallel tail worsens; initialized parallel completion much faster without material P99 regression in this fixture. Do not serialize actual MySQL redo/binlog on this evidence. Shared filesystem journal and device flush coalescing are possible explanations, not directly traced.

## Native Windows control

PowerShell 7, FileStream.Flush(true), serial, same 512 writes per lane, same 8/32 KiB sizes, 8 MiB fully initialized files on TEMP C:. Two sequential runs after guest probe, not randomized simultaneous A/B; different filesystem/cache/API and host state. Flush timing is elapsed managed/native flush call, not exact physical disk latency. Scoped temporary Windows files removed.

| Arm | Redo P99 ms | Binlog P99 ms | Redo max ms | Binlog max ms |
|---|---:|---:|---:|---:|
| 1 | 11.648 | 10.369 | 14.159 | 368.930 |
| 2 | 6.697 | 6.967 | 7.804 | 26.789 |

Native Windows flush itself reaches 368.930 ms, so WSL is not required to reproduce extreme elapsed flush delay. Cannot subtract these sequential observations to compute WSL overhead. No physical device fault established. Previous host inventory showed one visible CT1000P3PSSD8 SSD with C:/D:. No independently verified second physical disk for physical separation.

## Blockers and decision

WPR status initially not recording. Explicit DiskIO/FileIO start returned access denied 0x80070005; no ETW session started, no elevation or system settings change. No exact VHDX/NTFS/storage-stack request mapping. No exact MySQL internal sync-stage queue membership. This round is diagnosis, not production performance optimization. Unstable A/A invalidates further optimization claims: defer Zstd level comparison and redo/group scheduling until matched host baselines, no new production default. Next obtain administrator-authorized ETW trace (DiskIO, FileIO, storage flush, VHDX), correlate UTC windows and native events, then compare actual physical separation only if independent devices exist. Maintain full durability, existing concurrency and zero delay. No full CI or remote push.

Raw evidence: `~/projects/yihe-commit-tail-evidence-20261128/durable-barrier-stability-evidence.tar.gz`, SHA256 `f45cc73a5722a99e32a665fef3ffdd54252a0a8ea090b49d9c4cd6841f748a89`. Recorded data summary reproduced byte-for-byte.
