# Statistics response DTO and serialization reuse

Baseline 7a34a3a, cumulative PR #42. Replace the statistics and daily-statistics response maps with typed envelopes. Preserve the existing sorted field order, JSON names, explicit null/empty fields, timestamp and error semantics. Keep the daily stored JSON decoding path to preserve unknown fields and legacy number conversion. Reuse successfully encoded statistics for both the exact cache and the cold response; retain the original response/error path if encoding fails, and retain the cache's defensive ownership copy. Daily authorization uses the already resolved principal with the same live database authorization and isolation.

## Local benchmark evidence

Windows amd64 Ryzen AI 9 H 365, Go 1.27.4, GOMAXPROCS=2, three sequential 250ms samples per arm, median latency. Recorder reused; no database, request parsing or network costs included.

| Case | Before ns/op | After ns/op | Before B/op | After B/op | Allocations |
|---|---:|---:|---:|---:|---|
| Statistics cold DTO | 1845 | 853.5 | 985 | 561 | 25 -> 7 |
| Statistics hot DTO | 1596 | 643.7 | 873 | 449 | 25 -> 7 |
| 31 ready daily rows | 46799 | 16766 | 26029 | 8975 | 651 -> 37 |
| Cold cache encoding with typed DTO | 1631 | 1501 | 1073 | 985 | 14 -> 15 |

The cold cache encoding comparison uses both arms in the same candidate build; typed DTO comparisons are baseline then candidate, not ABBA. Reuse avoids repeated statistics object encoding, not the RawMessage validation/copy performed by encoding/json. The daily benchmark measures response construction/encoding of already decoded data, not actual per-day decrypt/parse cost. No system-level latency or COMMIT gain claimed. Reproduce with BenchmarkStatisticsResponseDTO, BenchmarkDailyResponseDTO and BenchmarkStatisticsCacheEncoding in the handlers package.

## Validation

Byte parity tests cover Unicode/HTML escaping, empty statistics, cached raw JSON, nonfinite values (safe 500), daily ready/pending/conflict rows, unknown stored JSON fields and timestamp offsets. Full Go test ./... without TEST_MYSQL_DSN (integration cases skip in that invocation), vet ./..., build ./..., module boundaries (63 packages, 210 imports, three documented exceptions), API purity and 118 OpenAPI paths passed.

Nine actual isolated MySQL 8.4.13 tests passed in 137.799s on loopback port 33500 with synchronous Redo/Binlog and ordered commits (1/1/1): TestDailyRebuildCorrectionsDeletionAndIsolation, TestHealthDailyBatchOrderAndExistingResultsMySQL, TestDailyWarmReadUsesCommittedSnapshot, TestHealthStatisticsHotCacheConsistency, TestHealthStatisticsHotCacheAuthorizationAndIdentity, TestHealthStatisticsHotCacheRequiresDatabaseValidation, TestHealthStatisticsHotCacheReportingOffset, TestHealthStatisticsHotCacheUnencodableTime, TestHealthStatisticsHotCacheOverflowResultConsistency. New focused test/benchmark file; production source increases 36 lines for explicit contracts. No schema, dependency, durability, permission or storage format changes. No new mixed-load benchmark, ETW capture, broader device-list DTO rewrite or database scan optimization this iteration. Final SHA requires remote CI.
