# Independent hot-path convergence, 2026-12-03

Baseline: Yihe main `7fdfc8a`. Source comparison: Suining #225, `f2f2cb01`. Preserve Yihe's ordered limiter reclamation, session error propagation, rotation and durable data paths. No schema or dependency changes.

Windows amd64, AMD Ryzen AI 9 H 365, Go 1.27.4, GOMAXPROCS=2. Two 100 ms measurements per side; arithmetic means of each pair (also the two-sample median). Sequential baseline/candidate measurements, not randomized or ABBA. These are short local microbenchmarks, not production throughput or interface latency.

| Path | Baseline ns/op | Candidate ns/op | B/op baseline -> candidate |
|---|---:|---:|---:|
| Command X1 | 7.873 | 3.348 | 0 -> 0 |
| Command S1 | 8.091 | 3.507 | 0 -> 0 |
| Command S6T | 3.093 | 3.089 | 0 -> 0 |
| Request ID, 64 bytes | 31.90 | 13.45 | 0 -> 0 |
| Telemetry default time | 762.8 | 257.3 | 128 -> 80 |
| Telemetry explicit time | 691.65 | 461.0 | 104 -> 80 |
| Notification IDs, 32 | 664.5 | 316.4 | 2536 -> 848 |
| Notification IDs, 512 | 6925.5 | 4155 | 26216 -> 13584 |
| Session create/destroy | 357.75 | 287.05 | 416 -> 288 |
| Session memory lookup | 23.92 | 15.905 | 0 -> 0 |
| JSON ASCII, 32 bytes selected | 5.070 | 2.288 | 0 -> 0 |
| Limiter saturated, 256 clients | 83.995 | 46.50 | 64 -> 0 |
| Limiter sweep, 4096 active clients | 720.05 | 325.55 | 0 -> 0 |

The initial compact limiter candidate regressed sweep latency to 1160.5 ns/op for 4096 active clients. The accepted design keeps the existing expiration-ordered list but stores window pointers directly, eliminating the map lookup during reclamation. Timestamp slots shrink from 24 to 8 bytes; this does not establish total process RSS savings. The command fast path retains a dedicated S6T check after a small initial regression. Existing test assertions for quota, order, trusted proxies and exact expiration are retained. Session token entropy remains 256 bits per token and secure random bytes are generated in one call. The original Yihe session lookup error semantics remain intact.

Linux SSSE3 BGR24 conversion was reviewed but not imported: neither checked WSL distribution exposed a usable Go compiler at the tested paths. Native Linux performance and pixel parity require separate validation. The database transaction scheduler and SQL worker polling were not changed; existing command maintenance and notification idle probes are retained. Notification placeholder optimization reduces local construction cost, not the number of database transactions.

Reproduction from backend: `go test ./internal/commands ./internal/deviceprotocol ./internal/handlers ./internal/notify ./internal/session ./internal/ratelimit ./internal/jsonscan -run '^$' -bench 'Benchmark(ResolveCommand|ValidRequestID|TelemetryParse|MessageIDs|SessionLifecycle|LimiterSaturated|LimiterSweepActive|Safe)$' -benchmem -benchtime=100ms -count=2`. Use the same benchmark fixtures on both source versions. Longer randomized or ABBA runs, Linux native coverage, real MySQL and mixed-arrival tests remain necessary before production performance claims.
