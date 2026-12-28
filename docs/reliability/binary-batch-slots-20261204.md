# Binary health identity lookup and batch selection slots

Baseline 4a62e2e, cumulative PR #42. Windows amd64, AMD Ryzen AI 9 H 365, Go 1.27.4, GOMAXPROCS=2 for microbenchmarks.

Read the existing BINARY(32) primary key directly instead of LOWER(HEX(sample_id)). Build one request-local identity-to-first-input-slot map during PrepareOwner. The lookup fills a contiguous prior-state slice, reusing the already generated canonical hex identity for authenticated payload opens. Selection preserves each intermediate accepted event and the final position per identity, including repeated identities in a batch. The lookup rejects malformed-width, unknown or repeated returned identities. RawBytes is consumed before the next scan. No new schema, authorization, crypto scope, transaction or durable storage format change. The prior-state slice is sized by input count (bounded 200), not distinct identity count; the reduction measured below is for distinct identities and is not a guarantee for duplicate-heavy inputs.

Sequential same-machine microbenchmark, 128 distinct records with stored lower versions; timed work includes constructing both state/index structures and selection, excludes database round trips, encryption and identity generation. Three 250 ms samples per arm, not ABBA:
- Baseline 11440, 11512, 11561 ns/op; 23248 B/op; 8 allocs/op.
- Candidate 4863, 5048, 5110 ns/op; 16296 B/op; 6 allocs/op.
- Median 11512 -> 5048 ns/op (2.28x); allocated bytes -29.9%, allocations -25%. The returned key field is 32 rather than 64 bytes before protocol framing. No claim about complete query traffic, transaction latency or physical write savings.
- Reproduce with BenchmarkBatchSelectionSlots, -benchmem -benchtime=250ms -count=3. On baseline use a map[string]storedSample and map[string]uint8 initialized for the same prepared records before selectBatch.

Local health and handler packages (without TEST_MYSQL_DSN, integration cases skip), targeted vet, module/API boundaries and OpenAPI checks passed. Previous SHA 4a62e2e remote Core CI/Security, real backend and Windows sidecar installation passed; HarmonyOS SDK build skipped by change scope. No new ETW trace or storage parameter experiment, no same-host Suining comparison.

Actual MySQL 8.4.13 on isolated loopback port 33492, full 1/1 durability and ordered commits: TestIndexedBatchPersistsAllVersionsAndTombstones, TestBatchVersionsHistoryAndConflictRollback, TestExistingSampleUpdateMySQL (plaintext and protected), TestProtectedWriteLookupAuthenticatesObsoleteRows, TestHealthGroupSignedHTTPMySQL and TestSOSReservedPoolUnderBusinessSaturation all passed. Signed grouped HTTP includes actual lost COMMIT OK, precommit failure, nonce collision and SOS interruption. Health 86.710s, handlers 36.051s. These are correctness tests, not system performance measurements.
