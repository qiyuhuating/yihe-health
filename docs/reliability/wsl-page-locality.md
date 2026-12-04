# Page write locality and repeated tablespace offsets

2026-11-28; LEADER native WSL2; MySQL 8.4.13, Go 1.27.4, 256 MiB buffer pool/redo capacity, O_DIRECT, doublewrite enabled, both commit durability settings 1. All tests use disposable synthetic fixture schemas. No production settings or schema changed.

## Fixed-arrival ABBA

Same compiled binary, packed-slab history, independent latest ciphertext, original indexes; A keeps final upsert input order, B sorts only distinct final current rows by binary primary key. Revision allocation, history event order and latest winner logic remain unchanged. Eight writers, 960 offered 64-sample uploads, 200 SOS arrivals, mixed login/profile; initial and final dirty-page/pending-write counts zero. Full-window file bytes divided by persisted history rows. Midpoints are means of two trial metrics, not pooled quantiles.

| Metric | A | B | Change |
|---|---:|---:|---:|
| Current sample tablespace B/sample | 207.64 | 200.06 | -3.65% |
| History tablespace B/sample | 1027.96 | 1019.05 | -0.87% |
| All data file B/sample | 1947.78 | 1914.16 | -1.73% |
| Doublewrite B/sample | 1175.91 | 1165.03 | -0.93% |
| Redo B/sample | 1498.12 | 1563.48 | +4.36% |
| Binlog B/sample | 629.13 | 629.33 | +0.03% |
| COMMIT P99 upper ms | 62.849 | 16.987 | -72.97% |
| SOS P99 ms | 375.217 | 98.434 | -73.77% |
| Samples/s | 4849.34 | 4948.39 | +2.04% |

COMMIT upper bounds A1/B1/B2/A2 95.499/16.596/17.378/30.200 ms; SOS dropped 0/0/0/2; accepted health uploads 935/956/957/943. Baseline instability and workload drops confound latency. Small physical file savings, higher redo: do not enable production. History order, tombstone fallback, replay, authenticated conflict rollback passed in actual MySQL.

A1 table attribution: health_change 61,603,840 B, health_sample 12,894,208 B, all data files 118,095,872 B. File-instance attribution excludes unrelated tablespaces/system and undo files; do not equate .ibd bytes with SSD NAND writes.

## Revision-index read gate

Existing idx_health_owner(old_id,revision) changes on revisions but permits broad ordered reads. With 6,144 current rows (5,952 dense, 192 sparse), hide index and execute actual LoadStatisticsSamples with identical results. Dense wide window: Handler_read_key 5,953 -> 11,905; Handler_read_rnd 0 -> 5,952; Sort_rows 0 -> 5,952; single elapsed observation 18,473 -> 22,538 us. Narrow and sparse window counters unchanged. Preserve index: no justified removal, no actual drop/write benchmark. Rule-window and unique-revision indexes retained.

## Actual file-offset diagnosis

Parent strace running under the same account is available even though attach/block-device tracing was not. Isolated MySQL launched with strace -f -v -qq -ttt -s 0 -yy -e trace=pwrite64,pwritev,pwritev2,io_submit. First trace used abbreviated AIO structs, excluded from page counts; second captured expanded structs. Use synthetic direct authenticated SaveProtected/COMMIT fixture (not HTTP or latency acceptance), eight owners, 24 rounds of 64 rows per owner in each phase (12,288 accepted events). First phase updates seeded records, second phase inserts fresh records; phases are sequential and differ in data size and extent growth. Both drain before/after. Each table's trace write bytes exactly match Performance Schema. Script counts successful synchronous bytes and accepted AIO submissions, reconciled after drain; no device completion tracing. Repeated offset includes allocation and initialization writes, not necessarily repeated SQL modifications. Multi-page writes are explicitly included.

| Phase | Table | Page writes | Distinct page offsets | Repeat writes | Repeat share | Max writes per offset |
|---|---|---:|---:|---:|---:|---:|
| Revision | health_sample | 568 | 493 | 75 | 13.20% | 4 |
| Revision | health_change | 1146 | 831 | 315 | 27.49% | 4 |
| Fresh | health_sample | 1632 | 1329 | 303 | 18.57% | 3 |
| Fresh | health_change | 809 | 771 | 38 | 4.70% | 3 |

Revision phase trace bytes: 9,306,112 current, 18,776,064 history. Fresh: 26,738,688 current, 13,254,656 history. Multi-page write page counts revision current/history 448/790; fresh current/history 896/448. AIO submission is not a hardware flush completion; strace perturbs timing and allocation/flush scheduling. No claim these percentages carry into untraced or production workloads. Next narrowly scoped question: separate extent initialization from repeated modified index/data pages, then test same-owner write coalescing only when it preserves every historical revision and the ACK/authorization boundary. No new architecture or durability downgrade.

Evidence archive on LEADER: `~/projects/yihe-commit-tail-evidence-20261128/page-locality-offset-evidence.tar.gz`, SHA256 `3e260ff0373ba4255675224aa24789f95dda578660eccd1aa08268b6104a50df`.

Retention note (2026-12-04): the rejected test-only write layout path was removed from the active source. Use historical commit 67bf079 to reproduce the experiment; original correctness evidence is retained.
