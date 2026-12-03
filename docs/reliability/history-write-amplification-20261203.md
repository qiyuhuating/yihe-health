# History write amplification and compact slab allocation

Cumulative baseline d63ef37. Windows amd64, AMD Ryzen AI 9 H 365, Go 1.27.4, disposable MySQL 8.4.13, 256 MiB buffer pool/redo capacity, GOMAXPROCS=8 for mixed workloads. Durability 1/1, ordered commits, full row images, doublewrite enabled, fresh fixture per arm, warm latest, eight health producers, 960 offered uploads of 64 samples each, 200 SOS, real auth/profile traffic. Initial/final dirty-page and pending write accounting drained. No production data or default setting changes.

Production already stores encrypted current samples as authenticated history references; latest still uses independent ciphertext. Previous owner revision-index read gates and hybrid-index physical evidence do not justify removing those indexes.

## Text vs existing packed slab (before allocation changes)

| Arm | Cipher B/sample | Complete data B/sample | Doublewrite B/sample | Redo B/sample | Binlog B/sample | History ibd B/sample | COMMIT P99 upper ms | SOS P99 ms | Health P99 ms | Health OK/rejected |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| A1 text | 532.63 | 2699.22 | 1609.22 | 1638.84 | 909.68 | 1687.78 | 20.893 | 34.0441 | 87.8458 | 958/2 |
| B1 slab | 252.94 | 1988.53 | 1242.13 | 1325.28 | 628.89 | 1020.53 | 20.893 | 31.9226 | 67.8357 | 960/0 |
| B2 slab | 252.94 | 1936.80 | 1190.40 | 1357.01 | 628.89 | 1013.87 | 23.988 | 33.6525 | 73.8684 | 960/0 |
| A2 text | 532.63 | 2676.92 | 1588.05 | 1622.63 | 909.74 | 1688.43 | 13.183 | 15.5505 | 26.7023 | 959/1 |

Average complete bytes per persisted history sample: cipher -52.51%, history ibd -39.74%, data -26.99%, doublewrite -23.92%, redo -17.76%, binlog -30.87%. MySQL instrumented file writes, not SSD/NAND bytes; COMMIT values are histogram bucket upper bounds. No stable tail improvement. All 800 SOS persisted. No queue drops. Both arms use MEDIUMBLOB in disposable fixtures only. Do not change production TEXT schema or writer by default.

## Allocation changes

Reuse the existing bounded, zeroed history buffer pool where the slab fits. Preserve the oversized independently allocated slab and existing >4 MiB fallback. Return the owned buffer even on sealing error for caller cleanup. Reuse private AAD bytes, preserving exact compact envelope domain suffix and active key identifier. Clear plaintext scratch. Independent random nonces and capacity-limited per-row ciphertext slices unchanged. No new pool or wire-format version.

Same-machine sequential microbenchmarks, GOMAXPROCS=2, three 250 ms samples per mode:
- Old slab 24301/24880/24529 ns/op, 39880 B/op, 323 allocs/op.
- New slab 17933/17473/17368 ns/op, 3497/3497/3496 B/op, 131 allocs/op.
- Text control before 33196/32708/32839 ns/op; after 32524/32211/32567 ns/op.
- Median slab 24.529 -> 17.473 us (1.40x), heap bytes 39880 -> 3497 (-91.23%), allocations 323 -> 131. Cipher size unchanged. Not an ABBA microbenchmark or end-to-end measurement.

## Optimized packed slab plus binlog compression

Both arms use optimized slab and independent latest. Change only binlog_transaction_compression OFF/ON (Zstd level 1, FULL row image). Server counters confirm ZSTD transactions in D and none in C; global counter deltas include setup/teardown.

| Arm | Compression | Complete data B/sample | Doublewrite B/sample | Redo B/sample | Binlog B/sample | COMMIT P99 upper ms | SOS P99 ms | Health P99 ms | Health OK/rejected | Samples/s |
|---|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| C1 | off | 1961.33 | 1214.93 | 1320.29 | 628.95 | 15.136 | 17.0182 | 29.8001 | 960/0 | 4966.33 |
| D1 | on | 2020.53 | 1274.13 | 1328.21 | 330.87 | 15.849 | 14.4295 | 24.5553 | 960/0 | 4940.18 |
| D2 | on | 2003.64 | 1255.68 | 1309.39 | 330.86 | 22.909 | 64.3173 | 54.2532 | 958/2 | 4928.67 |
| C2 | off | 1964.63 | 1216.67 | 1322.66 | 628.90 | 21.878 | 57.9626 | 63.7770 | 958/2 | 4859.96 |

Binlog B/sample -47.39% on packed slab; relative to earlier text arms about -63.63%, cross-series descriptive only. Data +2.50%, doublewrite +4.04%, redo -0.20%. COMMIT upper bound overlapping by arm and D2 SOS over 50 ms; no production promotion. All 800 SOS persisted, no queue drops, 2 health rejects per group. Zstd counters 3630 compressed transactions, 40,688,953 compressed bytes / 77,398,082 uncompressed bytes over D trials including setup. Restore server compression OFF and level 3 after experiment.

## Reproduction and limits

Disposable server with TEST_MYSQL_DSN, RUN_MIXED_SOS_AB=1, MIXED_FIXED_ARRIVALS=1, MIXED_SOS_AUTH=1, MIXED_SOS_WORKERS=8, YIHE_SOS_PRIORITY=1, MIXED_PHYSICAL_WRITE=1, MIXED_SOS_WARM_LATEST=1. Toggle MIXED_COMPACT_HISTORY=text/slab for first comparison, then slab in all arms and server compression OFF/ON for second. Run go test ./internal/handlers -run '^TestMixedSOSLatencyAB$' -count=1 -v. Change globals only in exclusive disposable server. No durability compromise.

No new production schema, no owner-revision index removal, no latest reference default, no compact history default, no compression default. Host IO variation remains material. Full CI, production-scale soak, Linux native kernel and same-host Suining comparison remain outstanding. The candidate allocation change only accelerates the existing experimental packed slab path; the general compact writer uses the same envelope format. No whole-system acceleration claim.
