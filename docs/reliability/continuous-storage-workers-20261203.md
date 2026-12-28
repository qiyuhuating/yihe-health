# Continuous integration: storage contention and idle workers

Base main 7fdfc8a, local integration of PRs #38–41 (1d436ec). No new PR or production configuration change. Windows amd64, Ryzen AI 9 H 365, Go 1.27.4, GOMAXPROCS=8, disposable MySQL 8.4.13 on loopback port 33484, 256 MiB buffer pool and redo capacity, innodb_flush_log_at_trx_commit=1, sync_binlog=1, ordered commits and binary logging enabled. Each arm creates a separate migrated schema, uses eight fixed-rate health producers (960 uploads of 64 samples), 200 SOS and real authentication/profile traffic. No production data. Existing SOS priority enabled, experimental grouping not enabled. Background worker edits were made during the storage series; the measured handler fixture does not start these workers. The comparisons do not estimate their effect.

## Storage cache ABBA

| Arm | Cache KiB | COMMIT P99 upper ms | SOS P99 ms | Health P99 ms | Health OK/rejected | Samples/s | Redo fsync count |
|---|---:|---:|---:|---:|---|---:|---:|
| A1 | 32 | 19.055 | 19.2746 | 37.485 | 959/1 | 5011.73 | 3264 |
| B1 | 128 | 25.119 | 45.2792 | 92.5863 | 959/1 | 4981.69 | 2977 |
| B2 | 128 | 25.119 | 43.554 | 101.3073 | 958/2 | 4993.97 | 2953 |
| A2 | 32 | 25.119 | 42.4829 | 73.2805 | 957/3 | 4948.40 | 2937 |

All 800 SOS acknowledged and persisted, zero queue drops. Binlog_cache_disk_use cumulative counter stayed at 959 throughout B1/B2, then increased to 1916 in A2; the counter includes fixture setup/teardown outside the timed window. No improvement in COMMIT tail established; do not promote 128 KiB cache. Restore 32 KiB.

## Existing experimental feedback ABBA

Same 32 KiB cache and fixture; the feedback arm adjusts the existing health admission limit only (not a production change).

| Arm | Feedback | COMMIT P99 upper ms | SOS P99 ms | Health P99 ms | Health OK/rejected | Samples/s |
|---|---|---:|---:|---:|---|---:|
| A3 | off | 16.596 | 25.5531 | 31.3489 | 957/3 | 5001.60 |
| C1 | on | 15.849 | 17.6543 | 26.8468 | 960/0 | 5002.20 |
| C2 | on | 21.878 | 34.1639 | 44.3359 | 960/0 | 4943.76 |
| A4 | off | 25.119 | 37.1183 | 92.4594 | 958/2 | 5005.90 |

C1 never changed limit 8; C2 reduced 8->7->6->5->4. All 800 SOS persisted, zero queue drops. Per-arm P99 ranges overlap; host variation is material. No causal gain established and no default change. COMMIT bounds from schema histogram, not pooled P99. Further compare transaction-start-only gating versus whole-upload limit under controlled contention, and measure queue delay and rejects alongside service tails.

## Worker improvements

- Durable telemetry: indexed due probe plus nonlocking oldest-pending check avoids useless claim transactions when an older retry blocks later ready rows; cold drain rolls back rather than COMMIT if no item processed. The positive probe is only a hint; guard acquisition, transactional order, retry state, and savepoints remain authoritative. The additional head lookup uses the existing pending index, which can scan/sort pending rows. Large backlog query-plan/latency validation and index-order alternatives remain open; no migration added.
- Care escalation: share exact due predicate with read-only probe; skip transaction when no case is due, rollback empty locked selection; atomic audit and fallback persist unchanged.
- Care queue metrics: combine bounded count and oldest timestamp into one read snapshot instead of two round trips.

Real MySQL tests: 32 blocked telemetry polls emitted zero BEGIN/COMMIT/ROLLBACK; queue processed in order after retry became due. 32 idle care cycles emitted zero BEGIN/COMMIT and 64 SELECT; overdue escalation audit and fallback still passed. The previous source performed two care metric SELECTs plus an escalation transaction per tick. No claim of reduced physical fsync count from read-only empty transaction elimination. Ten related Go packages passed without a MySQL DSN (integration tests skipped in that invocation); relevant vet, module boundaries, API purity and OpenAPI checks passed. Mixed tests are actual MySQL runs, not mocked. Full CI, large backlog, native Linux SSSE3 and cross-project comparison remain outstanding.

Reproduce the mixed workload with RUN_MIXED_SOS_AB=1, MIXED_FIXED_ARRIVALS=1, MIXED_SOS_AUTH=1, MIXED_SOS_WORKERS=8, YIHE_SOS_PRIORITY=1 and TEST_MYSQL_DSN pointing at a disposable isolated server. Set MIXED_COMMIT_FEEDBACK=1 only for feedback arm. Run go test ./internal/handlers -run '^TestMixedSOSLatencyAB$' -count=1 -v. Use server counters exclusively on isolated instance. Never alter production durability.
