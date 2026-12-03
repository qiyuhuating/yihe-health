# Health batch identity ownership and constant-time group budgeting

Baseline 993fc09, cumulative PR #42. Native Windows amd64, AMD Ryzen AI 9 H 365, Go 1.27.4, GOMAXPROCS=2 for microbenchmarks. No production database settings or schema changes.

## Changes

- Encode all multi-sample SHA-256 hex identifiers into a single pre-sized strings.Builder, then expose immutable 64-byte strings. Preserve digest inputs, byte values, revision reset and owner snapshot checks. No unsafe conversion, global pool or cross-request reuse. A retained individual ID can retain the bounded batch slab (maximum 200*64 bytes in validated batches); the single-sample path is unchanged.
- Count canonical payload bytes during existing preparation; carry the sum into joined batches. Use it for O(1) work-unit computation and the existing 1 MiB join limit. Reject oversize before building the identity map. Reuse the leader's units rather than evaluating them twice under the admission mutex. The count is immutable for the batch lifetime, not an estimate provided by the client. Grouping remains disabled by default.
- Preserve every authorization, version/history, encryption, nonce, SOS and transaction condition. No change to sample identity, SQL wire format or durability.

## Local microbenchmarks

Same source fixtures, sequential A then B, three 250 ms samples per arm, not ABBA. Median time and allocation counts for 128 records:

| Fixture | Baseline ns/op | Candidate ns/op | Baseline allocs/op | Candidate allocs/op | B/op both |
|---|---:|---:|---:|---:|---:|
| Identity single metric | 13172 | 12624 | 128 | 1 | 8192 |
| Identity mixed metrics | 12953 | 12565 | 128 | 1 | 8192 |
| Group work-unit calculation | 31.86 | 0.4982 | 0 | 0 | 0 |

Repeated final identity measurement after combining both changes: 12816 ns/op single metric, 12614 ns/op mixed, still 1 allocation each. Identity allocation count -99.22%; total allocated bytes unchanged and latency improvement modest. Group units are a small cached arithmetic operation measured on a fixed prepared batch, approximately 64x local benchmark ratio, not HTTP or transaction throughput. No claim of system-wide latency gain or COMMIT P99 gain.

## Correctness

Existing identity parity and owner-binding snapshot tests, canonical payload ownership and chunk tests pass. Added one focused group test covers prepared/joined exact work units and rejects a real oversized prepared payload with matching identities. Existing group queue and package tests pass. Actual isolated MySQL 8.4.13 with innodb_flush_log_at_trx_commit=1, sync_binlog=1 and ordered commits: seven tests passed:
- TestIndexedBatchPersistsAllVersionsAndTombstones
- TestBatchVersionsHistoryAndConflictRollback
- TestLatestForwardBatchAvoidsRescan
- TestLatestRefreshMultipleSeriesInOneBatch
- TestProtectedWriteLookupAuthenticatesObsoleteRows
- TestHealthGroupSignedHTTPMySQL (real precommit failure, dropped COMMIT OK and fresh nonce replay, nonce collision rollback, signed SOS during group preflight)
- TestSOSReservedPoolUnderBusinessSaturation

Three related Go packages passed without TEST_MYSQL_DSN (DB cases skip in this separate invocation); targeted vet, module/API boundaries (63 packages, 210 internal imports, three documented exceptions; 1542 tracked paths), OpenAPI 118 paths and diff checks passed. Remote previous SHA backend job still running at last query. No new native ETW capture: previously confirmed non-administrator session, no privilege changes. No repeated storage parameter experiment or cross-project comparison.

Reproduce: go test ./internal/health -run '^(TestGroupWorkUnitsAndJoin|TestBatchIdentityMetricSuffixParity|TestPreparedOwnerSnapshotCannotSurviveBindingChange)$' -bench '^(BenchmarkGroupWorkUnits|BenchmarkBatchIdentityMetricSuffix)$' -benchmem -benchtime=250ms -count=3, with GOMAXPROCS=2. Use the same group benchmark fixture on the baseline. Use TEST_MYSQL_DSN only on an exclusive disposable server for DB tests.
