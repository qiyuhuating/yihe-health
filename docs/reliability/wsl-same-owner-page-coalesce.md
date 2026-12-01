# Same-owner adjacent transaction coalescing and stable index page attribution

2026-11-28. LEADER WSL2 native Linux filesystem, MySQL 8.4.13, Go 1.27.4, GOMAXPROCS=8, 256 MiB buffer pool and redo capacity, O_DIRECT, both log durability settings 1 and Doublewrite enabled. Disposable schemas only. No production handler, schema or MySQL settings changed.

## Scope

Existing protected SaveProtected handles an ordered batch of up to 200 samples, collapses only current rows, retains every accepted historical revision. Experimental fixture pairs two already-available 64-sample uploads from the same device and binding (8 owners, 24 pairs each, 24,576 events per measured trial). Same record IDs and sample time; every member updates versions; no new logical rows during measured phase. Eight owners are visited serially, not concurrent HTTP arrivals. Each fixture seeds 512 rows, validates lock-held credentials and binding, warms latest, and injects rollback and same-version conflict before measurement. A uses two separate durable transactions; B merges the two logical batches into one SaveProtected and commit. Every successful cursor is returned only after COMMIT. This is not a production queue; signed nonces, SOS admission, arbitrary duplicate/conflict isolation, unknown commit outcomes and async projection publication are not implemented.

## ABBA, untraced

Same precompiled binary per four arms, packed slab history, independent latest ciphertext, original schema indexes. Drained initial and final dirty pages and pending writes/fsyncs. All 384 logical uploads successful in each trial. All 25,088 history rows including seeded rows were authenticated, checked in per-owner version order; latest and current row counts verified. Acks measured from the pair being ready, no additional group formation delay; throughput from closed-loop storage service only. File counters measure MySQL file write bytes, not SSD media bytes.

| Arm | Commit count | Logical ack P99 ms | COMMIT P99 ms | Events/s | Current table B/event | History B/event | Data B/event | Doublewrite B/event | Redo B/event | Binlog B/event |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| A1 | 384 | 70.145 | 23.536 | 3625.35 | 393.33 | 1258.00 | 2360.00 | 1208.67 | 1496.56 | 609.17 |
| B1 | 192 | 42.015 | 21.644 | 10134.87 | 50.00 | 1227.33 | 1753.33 | 905.33 | 958.19 | 453.46 |
| B2 | 192 | 33.645 | 15.237 | 10028.58 | 363.33 | 1232.67 | 2082.67 | 931.33 | 948.31 | 453.46 |
| A2 | 384 | 44.275 | 10.496 | 5544.33 | 368.67 | 1235.33 | 2254.67 | 1103.33 | 1484.79 | 609.17 |

Midpoints (means of two per-arm results; not pooled percentiles): current sample B/event 381.00 -> 206.67 (-45.76%); history 1246.67 -> 1230.00 (-1.34%); data 2307.33 -> 1918.00 (-16.87%); doublewrite 1156.00 -> 918.33 (-20.56%); redo 1490.68 -> 953.25 (-36.05%); binlog 609.17 -> 453.46 (-25.56%); logical ack P99 57.210 -> 37.830 ms (-33.88%); COMMIT P99 17.016 -> 18.440 ms (+8.37%); throughput 4584.84 -> 10081.73 events/s (+119.89%). Current file bytes vary substantially B1/B2 due in part to potential file growth; not all byte savings can be attributed to repeat page flushing.

One additional diagnostic arm uses one transaction with two separate SaveProtected calls (no row consolidation). 192 commits, 384 logical uploads, current B/event 392.67, history 1245.33, data 2202.67, doublewrite 1051.33, redo 1460.17, binlog 607.55, ack P99 53.829 ms, COMMIT P99 13.090 ms, 8041.46 events/s. This single run suggests reducing commits alone does not remove row/image/redo modification overhead. Do not treat it as a full A/B comparison.

## Previous trace reclassification

Reprocess the prior e7f5d11 trace with an explicit single-only category (exclude every offset touched by any multi-page write). Revision current 75 -> 75 repeat writes, history 315 -> 46; fresh current 303 -> 176, history 38 -> 38. The excluded operations may include extent growth/initialization or real multi-page writes. This is a conservative separation, not definitive causality. Every byte remains accounted for.

## Page-layout trace

Parent strace captures pwrite64 and expanded AIO submissions, reconciled with Performance Schema for each table. Snapshot only 74-byte page headers at drained endpoints, using page type 17855 and index ID joined to INNODB_INDEXES. No page contents exported. Stable endpoint metadata is not proof of index ownership at every intermediate instant; new/end-only pages separately attributed. Exclude all offsets touched by any multi-page write for the conservative single-only count. Growth refers to offsets beyond initial file size, not proof of initialization. One traced serial run and one traced coalesced run, not a latency benchmark.

| Table | Serial all page writes | Coalesced all page writes | Serial single-only repeats | Coalesced single-only repeats | Serial growth repeats | Coalesced growth repeats |
|---|---:|---:|---:|---:|---:|---:|
| health_sample | 605 | 577 | 112 | 84 | 50 | 39 |
| health_change | 1887 | 1885 | 54 | 49 | 595 | 593 |

Current sample repeat writes -25.0% (112 -> 84), all page writes -4.63%; history single-only repeats -9.26%, all page writes -0.11%. Exact same distinct offsets count (493 current, 1278 history) across these fixture arms. Trace bytes current 9,912,320 -> 9,453,568; history 30,916,608 -> 30,883,840. Both byte totals reconcile exactly, delta zero. Current pages covered by multi-page writes: 448 in each arm; history 1238 in each arm. Trace output classifies repeat counts by endpoint-confirmed index ID and level.

| Index (current table, single-only, classified at end) | Serial repeats | Coalesced repeats |
|---|---:|---:|
| PRIMARY leaf | 21 | 14 |
| idx_health_rule_window leaf | 37 | 25 |
| idx_health_owner leaf | 26 | 19 |
| Unique revision leaf | 11 | 14 |
| idx_health_rule_window internal | 3 | 2 |
| idx_health_owner internal | 3 | 2 |
| Unique revision internal | 2 | 2 |

The primary leaf pages are stable at both endpoints; the other end-only leaf categories may include new or recycled pages. History primary leaf repeats 33 -> 27 at end, owner-history secondary leaf repeats 11 -> 12. No assertion that all index-level repeat writes improve. The trace does not establish SSD/NAND write amplification or exact causal attribution, and traced latency is deliberately excluded from comparison. Further strengthened correctness tests in both trace arms verify every committed member cursor against the final event of its logical upload, confirm old snapshot visibility before commit, inject transaction-connection termination via KILL CONNECTION (no successful ACK), roll back a conflicting group, revalidate binding epoch on the locked device row, authenticate all history and latest, and verify durable row counts. The original untraced binary did not include the added cursor and KILL gates; both gates passed on the trace binary. No power failure or commit-unknown-after-server-commit test.

## Decision

Strong candidate for same-owner revision-heavy work already queued at the same time. Retain as test-only. Do not group unrelated owners or wait to fill a pair. Before production, implement a bounded same-device group at the existing admission boundary with no artificial delay, preserve per-request validation and signature nonce atomicity, independently handle mixed duplicates and conflicts, publish only post-commit projections, revalidate each member under the locked binding, define unknown-commit retry behavior, and verify SOS and fairness in fixed-arrival mixed HTTP ABBA. Avoid changing encryption, existing index definitions or durability for this candidate. Fresh inserts/low overlap have not been benchmarked. No production deployment or remote push.

Raw evidence on LEADER: `~/projects/yihe-commit-tail-evidence-20261128/same-owner-page-coalesce-evidence.tar.gz`, SHA256 `603abbdbf64039659b3ac893b121ea2a9a0b47121f448568d02bae1e4f666852`.
