# Existing-row update and cumulative branch acceptance

Baseline d081130 on main 7fdfc8a, cumulative branch includes PRs #38–41 and later local work. Windows amd64, Ryzen AI 9 H 365, Go 1.27.4, isolated MySQL 8.4.13 on loopback port 33488, 256 MiB buffer pool and redo capacity, GOMAXPROCS=8, full synchronous durability, ordered commits and Doublewrite. No production data or settings changed.

## Candidate and decision

The pre-existing experimental UPDATE uses a derived VALUES table, converts 64-character hex identifiers via UNHEX, and requires that every target existed under the owner clock. A candidate supplied 32-byte keys directly. Without an explicit binary cast, the real MySQL plaintext and protected tests both failed with error 1366 (incorrect string value). With CAST(? AS BINARY(32)), both tests passed including current and historical revisions, deletion/resurrection, conflicts, duplicates, encrypted sample references and mixed-insert fallback. No immutable identity assignments removed; doing so would need a separate storage compatibility gate. A byte count of a parameter is not its actual wire or disk cost.

Compare default UPSERT (A) against the modified opt-in UPDATE (B), same source across four arms. This is not a separate comparison against the previous experimental hex UPDATE. Eight fixed-rate health producers offer 960 uploads of 64 events and 200 SOS per arm, real profile/authentication traffic, warm latest, original production TEXT and index definitions, group feature OFF. Data and file counters include initial and final dirty-page drain. Normalized by successful health samples.

| Arm | Path | Health OK/rejected/dropped | SOS OK | COMMIT P99 upper ms | SOS P99 ms | Health P99 ms | Samples/s |
|---|---|---|---:|---:|---:|---:|---:|
| A1 | UPSERT | 957/3/0 | 200 | 23.988 | 32.3712 | 107.2216 | 4897.57 |
| B1 | UPDATE | 957/2/1 | 200 | 47.863 | 99.7570 | 174.2545 | 4959.09 |
| B2 | UPDATE | 959/1/0 | 200 | 19.953 | 25.2465 | 42.7726 | 4945.89 |
| A2 | UPSERT | 957/3/0 | 200 | 18.197 | 22.5088 | 30.5132 | 4986.40 |

| Arm | Data B/sample | Doublewrite | Redo | Binlog | Current ibd | History ibd |
|---|---:|---:|---:|---:|---:|---:|
| A1 | 2677.70 | 1586.56 | 1683.84 | 909.57 | 200.89 | 1691.15 |
| B1 | 2668.07 | 1576.93 | 1672.74 | 909.64 | 196.88 | 1693.83 |
| B2 | 2747.93 | 1659.06 | 1658.64 | 909.76 | 190.33 | 1684.69 |
| A2 | 2681.45 | 1590.30 | 1656.58 | 909.63 | 195.54 | 1690.35 |

Mean per-arm metrics: data +1.06%, Doublewrite +1.86%, Redo -0.27%, Binlog +0.01%, current table -2.33%. COMMIT histogram upper mean 21.0925 -> 33.908 ms; SOS P99 mean 27.44 -> 62.50175 ms. 800/800 SOS persisted, one ordinary client queue drop in B1. Host I/O variability remains material; this does not establish that the candidate caused all tail regression. No stable benefit and one failed SOS latency gate. Reverted the binary candidate and kept default UPSERT; original opt-in hex UPDATE unchanged. No new production code or schema from this particular experiment.

Retain owner revision index: previous actual read-plan evidence in wsl-page-locality.md shows dense-window extra random reads and sort on hiding it. Neither the current experiment nor previous page traces justify dropping it. No new page-level trace or SSD attribution.

Reproduce candidate only on disposable fixture: in existing_update.go use ROW(CAST(? AS BINARY(32)),?,?,?,?,?,?,?,?,?,?,?) and s.sample_id=v.sample_id, in store.go use item.key[:] instead of item.id for the existing UPDATE branch; run TestExistingSampleUpdateMySQL. For ABBA use TEST_MYSQL_DSN, RUN_MIXED_SOS_AB=1, MIXED_FIXED_ARRIVALS=1, MIXED_SOS_AUTH=1, MIXED_SOS_WORKERS=8, YIHE_SOS_PRIORITY=1, MIXED_PHYSICAL_WRITE=1, MIXED_SOS_WARM_LATEST=1, YIHE_HEALTH_GROUP=0, HEALTH_LATE_DEVICE_LOCK=0; toggle MIXED_EXISTING_UPDATE=0/1 and run TestMixedSOSLatencyAB. Do not apply candidate to production. Full CI, native desktop verification and same-host Suining system comparison remain outside the measured evidence.

## Final cumulative acceptance

Full Windows Go 1.27.4 test, vet and build (go test ./... without TEST_MYSQL_DSN skips MySQL integration), module boundaries (63 packages, 210 imports, 3 documented exceptions), API purity, OpenAPI 118 paths and git diff checks passed. Additional actual MySQL gates on the final retained code passed: TestOwnerRevisionIndexReadMySQL (dense window 5952 rows; hiding index increases Handler_read_key 5953 -> 11905, Handler_read_rnd 0 -> 5952, Sort_rows 0 -> 5952), TestIdleWorkerPreservesDurableOrder (migration rollback/reapply, zero idle transaction commands), TestCapabilitySkipsNotDueCommands (32 ticks, zero UPDATE and 32 SELECT), TestOverdueSOSCreatesEscalationAuditAndFallback (32 idle cycles, zero BEGIN/COMMIT and 64 SELECT).

PR #38's Core CI failure came from npm audit high severity GHSA-37g9-w4hg-h9qr (ws 8.22.0), not frontend compilation. The compatible happy-dom transitive ws lockfile update to 8.23.1 changes only three lockfile fields. Node 26.14.0/npm 11.21.3: clean frontend install, API tooling install, API check, typecheck, 53 test files/216 tests and production build passed. Existing Vue component-resolution warnings occurred in tests. Official-registry lockfile audit --audit-level=high exited zero; five moderate findings remain. Configured local npmmirror audit returns HTTP 404 because the endpoint is unsupported, not a clean audit; no global npm configuration or CI thresholds changed. Full remote CI and native desktop shutdown/install on this cumulative SHA remain pending. Earlier #38 native Windows code check and sidecar install succeeded on its own SHA, not this final SHA.

Retention note (2026-12-04): the rejected test-only write layout path was removed from the active source. Use historical commit 67bf079 to reproduce the experiment; original correctness evidence is retained.
