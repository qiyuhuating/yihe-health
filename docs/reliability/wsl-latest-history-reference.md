# Latest history references, compact series index and cipher slab

2026-11-28. Experimental branch based on 83da67b. LEADER WSL2, MySQL 8.4.13, Go 1.27.4, GOMAXPROCS=8. Native Linux filesystem, disposable private Unix socket MySQL, O_DIRECT, 256 MiB buffer pool and redo capacity, both commit durability settings 1. No production schema or writer changed.

## Representation and migration

A latest row can hold a single 0x01 marker. The resolved history event must authenticate under its owner/revision/sample identity and match the latest device ID, epoch and exact series hash; a deleted sample is rejected. New winning protected events are written in the same transaction. Cold/fallback paths compare the authenticated history against the independently decoded sample before selecting the reference, and keep standalone encryption when an imported row lacks protected history. Rekey authenticates every latest reference and rotates the history value once. The bounded offline migration page authenticates both copies, uses exact clustered cursor, byte-safe CAS and atomic commit; reverse direction reseals a standalone latest envelope. Do not run with live writers, readers, or rotation.

## First mixed ABBA

A = standalone latest ciphertext; B = latest history references. Both arms packed history, eight ready owners, 960 offered health uploads of 64 samples, 200 offered SOS, mixed profile/login workload. Initial backlog was not matched. Source refactoring outside the experimental flag happened between some test builds; this is exploratory evidence, not an isolated final acceptance run.

| Arm | COMMIT P99 upper ms | SOS P99 ms | SOS successful | Health P99 ms | Samples/s | Data B/sample | Doublewrite B/sample | Redo B/sample | Binlog B/sample |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| A1 | 16.596 | 34.220 | 200 | 103.323 | 4978.65 | 1803.21 | 1056.03 | 1491.54 | 629.31 |
| B1 | 16.596 | 149.613 | 200 | 143.444 | 4955.81 | 1782.08 | 1031.77 | 1519.14 | 618.95 |
| B2 | 45.709 | 230.494 | 200 | 412.150 | 4835.01 | 1732.96 | 954.08 | 1477.86 | 618.78 |
| A2 | 79.433 | 835.464 | 194 | 669.350 | 4774.26 | 1821.13 | 1019.24 | 1503.19 | 629.15 |

A/B midpoints: COMMIT 48.014 -> 31.152 ms, SOS 434.842 -> 190.054 ms, throughput 4876.46 -> 4895.41 samples/s. A2 dropped 6 SOS requests, A1/B1/B2 completed all 200. Data per durable sample -3.02%, Doublewrite -4.31%, Redo +0.08%, Binlog -1.65%. Midpoints are means of per-trial percentiles, not pooled quantiles. File instrumentation measures MySQL bytes, not physical SSD writes. The baseline extremes prevent a stable tail claim.

## Controlled repeat ABBA

Same fixed-arrival workload and reference arms, fixed source for the four measured runs. Every run starts with 0 dirty pages; thresholds restored before measurement to 90% / 10%, both durability parameters 1. Fresh migrated schema per trial, not an identical host or full disk-cache state. All four fixtures passed; B rows also independently authenticated.

| Arm | COMMIT P99 upper ms | SOS P99 ms | SOS successful | Health P99 ms | Samples/s | Latest cipher bytes | Data B/sample | Doublewrite B/sample | Redo B/sample | Binlog B/sample |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| A1 | 83.176 | 503.621 | 198 | 351.342 | 4861.98 | 2688 | 1538.44 | 780.19 | 1482.79 | 629.02 |
| B1 | 10.965 | 105.203 | 200 | 111.031 | 4901.47 | 8 | 1648.23 | 900.28 | 1497.10 | 618.99 |
| B2 | 12.589 | 41.768 | 200 | 171.546 | 4879.16 | 8 | 1685.04 | 934.74 | 1511.03 | 619.02 |
| A2 | 27.542 | 130.564 | 200 | 338.365 | 4947.04 | 2688 | 1651.19 | 896.13 | 1484.92 | 629.26 |

| Arm | Arrival accounting | Dirty pages | Reference count |
|---|---|---:|---:|
| A1 | offered=960 completed=945 rejected=2 queue_dropped=13 sos_offered=200 sos_dropped=2 feedback=false | 0 | 0 |
| B1 | offered=960 completed=958 rejected=2 queue_dropped=0 sos_offered=200 sos_dropped=0 feedback=false | 0 | 8 |
| B2 | offered=960 completed=955 rejected=3 queue_dropped=2 sos_offered=200 sos_dropped=0 feedback=false | 0 | 8 |
| A2 | offered=960 completed=949 rejected=2 queue_dropped=9 sos_offered=200 sos_dropped=0 feedback=false | 0 | 0 |

Midpoints: COMMIT 55.359 -> 11.777 ms (-78.73%), SOS 317.093 -> 73.485 ms (-76.83%), health 344.853 -> 141.289 ms (-59.03%), throughput -0.29%. Both B COMMIT upper bounds below both A; B completed all 400 SOS, A completed 398. Latest ciphertext 2,688 -> 8 bytes (-99.70%). Binlog -1.61% per persisted sample, but data +4.50%, Doublewrite +9.47%, Redo +1.36%. Do not infer causal physical write reduction or certify production P99 from these four trials. A baseline still varies by ~3x; no production-scale read/write or host physical I/O measurement. The final fail-closed inline-marker guard was added after the measured binaries were built; final targeted tests must pass separately.

## Index candidate

Actual latest recomputation, daily aggregation and window statistics adapted to compact_series_key plus full-byte equality. MySQL fixture with long Unicode device identity and a differing decoy preserved exact query results after dropping the old index. Existing rule window and cover indexes remain untouched. Prior separate index size probe: short identities 97 -> 97 pages, long identities 361 -> 97 pages. No full read/write ABBA for index, no blanket index removal.

## Cipher slab

One bounded slab (max 4 MiB; larger batches keep original per-envelope path), precomputed total and reusable plaintext prefix scratch. Each record keeps independent random nonce, tag and AAD, capacity-limited argument segment. No pool retention of plaintext. 64-row construction benchmark, three 300 ms repetitions, medians: packed 29,785 ns/op, 40,088 B/op, 450 allocations; slab 28,289 ns/op, 40,088 B/op, 387 allocations. Construction -5.02%, allocation count -14.0%. No reduction in logical cipher size. Actual 64-event slab insert and full rekey passed; simulated reader retaining only the new key authenticated latest and all 64 events. No real key retirement authorized.

## Restore drill

MySQL-native client verified against fixture server UUID, Unix socket supported explicitly. mysqldump --single-transaction --quick --routines --triggers --hex-blob, restore into a separately owned empty schema, verify every history JSON and the exact latest winner, check references. The final migration drill authenticated the old standalone value, dry-run, converted to 1-byte reference, materialized back, then tested incremental reference writes, cold rebuild and tombstone fallback. Independent ciphertext 307 B, reference 1 B. Fixture archive 115,168 bytes, four history records byte-identical after restore. Restored history removal was detected. No production backup or production migration executed.

## Adoption gates

Review the reference layout and deployment/rollback tooling independently. Deploy reader support before schema widening; retain old backups and keyring. Quiesce writers for MEDIUMBLOB DDL and bounded migrations; verify all references and historical records, take a fresh verified backup. Never narrow binary history to TEXT until every compact event is authenticated and materialized to legacy JSON ciphertext, and every latest marker materialized if rolling back to an older binary. Add the compact series index before switching queries; drop old wide index only if production identity distribution and plan/read/write evidence justify it. Full-scale restore and stable SOS/COMMIT acceptance remain required.

Final targeted hardening tests (malformed inline reference rejection, existing sample reference maintenance, latest rebuild/migration/restore, compact series queries and full rekey) passed. Raw evidence on LEADER: `~/projects/yihe-commit-tail-evidence-20261128/latest-reference-evidence.tar.gz`; SHA256 `38fd38027b2908387559dfb35ec5485d46be6d435786ab3bc63cd30303e6ea41`.
