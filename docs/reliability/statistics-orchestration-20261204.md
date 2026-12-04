# Statistics transaction orchestration and incremental allocation

Baseline 68d2928, cumulative PR #42. Separate cache lookup decisions from the HTTP transaction owner. Three verified cache-hit cases share a single COMMIT-before-response path; the incremental projection is still published only after successful COMMIT. The cold path retains COMMIT before aggregation and cache publication. All four success cases use the same response construction. Cache key serialization, reporting offsets, TTL comparisons, revision checks, fallback and observability semantics remain unchanged. Pass the already authenticated session principal to the scoped resident transaction helper in statistics/latest; all live duty/family authorization SQL and shared locks remain unchanged. Existing wrapper serves callers that have not resolved a principal. No new database schema, configuration or security exception.

For core incremental projection, allocate the changed-point slice only when there is a retained point in the target window. For pure deletion/outside-window updates, continue checking existing identities before deciding to share immutable columns. Keep the original updated-map allocation after the lazy-map candidate incurred an extra allocation for ordinary correction.

## Microbenchmark

Windows amd64 Ryzen AI 9 H 365, Go 1.27.4, GOMAXPROCS=2, 4096 existing points and 128 changes. Same fixture, three sequential samples per arm; baseline 200 ms, final candidate 250 ms per sample, not ABBA.

| Case | Baseline ns/op | Final ns/op | Baseline B/op | Final B/op | Allocations |
|---|---:|---:|---:|---:|---|
| Correction | 70533 | 68655 | 174416 | 174416 | 11 -> 11 |
| Outside window | 33162 | 32272 | 18664 | 13800 | 5 -> 4 |

Median elapsed time descriptive only, not a measured HTTP improvement. Outside-window bytes reduced 4864 (-26.06%). Reproduce go test ./internal/handlers -run '^$' -bench '^BenchmarkApplyCoreChanges$' -benchmem -benchtime=250ms -count=3 on both revisions. Core remains optional and off in standard Go builds.

## Validation

Ten actual isolated MySQL 8.4.13 tests (loopback 33494, synchronous Redo/Binlog and ordered commits 1/1/1) passed: HealthBindingEpochAndStatistics, HealthStatisticsHotCacheConsistency, HealthStatisticsHotCacheAuthorizationAndIdentity, HealthStatisticsHotCacheRequiresDatabaseValidation, HealthStatisticsHotCacheReportingOffset, HealthStatisticsHotCacheUnencodableTime, FamilyStatisticsRevisionSharesSnapshotWithoutOwnerLock, HealthLatestUsesCurrentFamilyOwnership, LatestUsesSingleAuthorizedConnection, DeferredCoreAdvancePreservesCommitOrder. First seven 99.779s; last three 40.038s. Default build for these database tests. Separate Windows handlers/health/careworkflow packages without DSN, vet, module/API boundaries, OpenAPI and diff checks passed. WSL Ubuntu 24.04 native Go 1.27.4 and Rust/CGO yihecore build from isolated source archive, core column parity, core LRU, queue and statistics cache unit tests passed. Initial WSL direct worktree git archive failed because the Windows absolute gitdir is inaccessible there; Windows-created tar archive resolved this. Native-tagged HTTP/MySQL tests not run locally. Full remote CI for final SHA pending; at last check 68d2928 security and other scoped checks passed, backend and Windows installation still running. No new ETW trace or stable COMMIT P99 gain, no same-host cross-project measurement. No tests removed: existing tests provide required coverage. Production control flow simpler, total production lines increase due to explicit lookup state and extracted decision function.
