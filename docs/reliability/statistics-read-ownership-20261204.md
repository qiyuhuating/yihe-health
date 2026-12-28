# Statistics read ownership and latest identity reuse

Cumulative baseline a0c21c7, PR #42. Windows amd64, AMD Ryzen AI 9 H 365, Go 1.27.4, GOMAXPROCS=2 for the microbenchmark. No production database configuration, schema, authentication scope or storage-format change.

- Statistics sample and incremental change reads use the existing 32-byte binary identities rather than SQL hexadecimal conversion. Plain sample reads only encode identities when requested. Ciphertext authentication still receives the canonical lowercase hexadecimal identity. SQL RawBytes are consumed before the next row, and the decoded Sample/Record values own their fields.
- Use one private sequential decrypt scratch per statistics query. Keep the existing independent ownership for returned raw history-page payloads. Missing sample payloads, inconsistent ciphertext, wrong identity and authentication failures remain errors.
- Latest refresh carries the prepared binary identity forward, or reads the binary key on the fallback path. SQL upsert keys use one lazily allocated batch backing array. Compare exact series fields instead of hashing the authenticated prior sample again. Preserve timestamp/revision tie-breaking, key rotation and deletion/backward-correction fallback. No new index or SQL round trip.
- The new focused MySQL regression reads mixed encrypted/plaintext current samples and changes, checks retained identity, values, metadata and timestamps after row reuse, and rejects corrupted history ciphertext.

## Decode benchmark

128 encrypted history references, actual authenticated open and go-json Sample decode, both arms retaining all decoded samples. Three sequential 250 ms samples per arm, same fixture and build, not ABBA. SQL and persistence excluded.
- Owned: 181438, 182644, 185042 ns/op; 162340, 162337, 162336 B/op; 1646 allocs/op.
- Reuse: 173775, 175126, 175304 ns/op; 109476, 109482, 109479 B/op; 1519 allocs/op.
- Median 182644 -> 175126 ns/op (-4.12%); 162337 -> 109479 B/op (-32.56%); 127 fewer allocations per 128 rows. No quantified claim for latest refresh CPU or transaction lock duration.
- Reproduce: go test ./internal/health -run '^$' -bench '^BenchmarkStatisticsAuthenticatedDecode$' -benchmem -benchtime=250ms -count=3, GOMAXPROCS=2.

## Correctness

Isolated MySQL 8.4.13 loopback port 33493, verified synchronous Redo/Binlog and ordered commit (1/1/1). Six tests passed: TestLatestForwardBatchAvoidsRescan, TestExperimentalLatestReferenceMySQL (optional restore drill not enabled), TestLatestRefreshMultipleSeriesInOneBatch, TestStatisticsCommittedSnapshot, TestLatestColdAndWarmAgreeOnSubMicrosecondTies, TestStatisticsReadOwnershipMySQL (90.068s). After changing the SQL key backing array, forward and multi-series tests repeated on final source (36.867s). Local health/handlers/deviceworkflow package tests without DSN (integration cases skipped in that invocation), targeted vet, module boundaries, API purity and OpenAPI passed. Initial RawBytes/RawMessage assignment compilation error corrected before tests. Previous SHA a0c21c7 security and other scoped gates passed, backend and Windows installation still running at last inspection. No ETW capture, new mixed-load COMMIT measurement, full restore drill, or same-host Suining comparison this iteration.
