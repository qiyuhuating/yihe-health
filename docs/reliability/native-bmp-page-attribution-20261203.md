# Native BMP and repeated-page attribution

Baseline baed5f5, AMD Ryzen AI 9 H 365, WSL2 Ubuntu 24.04, cached Go 1.27.4 linux/amd64, GCC 13.3, CGO_ENABLED=1, GOMAXPROCS=2. Adapt the remaining Suining #225 (f2f2cb01) BGR24 SSSE3 kernel, with runtime ISA dispatch and scalar fallback. Every vector load lies inside its row (at least six source pixels for a 16-byte read, four consumed); no padding or tail overread required. Existing 32-bit and bitfield paths unchanged. Expanded existing pixel test over widths 1–7 and 63–70, both orientations and both channel counts, including truncation rejection. Linux CGO/PureGo and Windows imagecodec/PureGo tests passed; vet and architecture/API gates passed.

## Native benchmark ABBA

The exact same 1920x1080 decode benchmark, 300 ms, three samples per arm. Local native Linux filesystem, isolated temporary module copies; no production data.

| Arm | BGR24 ns/op | BGR32 ns/op |
|---|---|---|
| A1 | 1418279, 1400352, 1389037 | 1885835, 1871669, 1930545 |
| B1 | 925058, 894842, 927526 | 1915228, 1884163, 1883760 |
| B2 | 939738, 962837, 952308 | 1948684, 1985872, 2002329 |
| A2 | 1437100, 1448494, 1459579 | 1953533, 1967983, 2015165 |

Pooled medians: BGR24 1427689.5 -> 933632 ns/op (1.529x, -34.61%); BGR32 1942039 -> 1931956 ns/op (approximately flat). Both use two allocations and approximately 8,298,560 B/op. These decode results do not establish HTTP or whole-system acceleration. Windows and non-CGO code paths unchanged.

Reproduce from backend: go test ./internal/imagecodec -count=1; go test -tags purego ./internal/imagecodec -count=1; CGO_ENABLED=1 GOMAXPROCS=2 go test ./internal/imagecodec -run '^$' -bench '^BenchmarkDecodeBMP$' -benchmem -benchtime=300ms -count=3. Run identical fixtures on both source versions.

## Replay of existing page trace

Update analyze-page-offsets.py to report a disjoint partition of all repeated page writes: bulk-touched offsets, stable index header at both endpoints, end-only index classification, and unresolved single-only writes. Retain legacy summaries. Report byte reconciliation even when a table has no matching trace entries; a nonzero expected count can no longer disappear. The focused synthetic test exercises each category and missing-table reporting; all 47 reliability script tests passed.

Replay archived November 28 raw trace and endpoint logs in WSL, archive SHA256 603abbdbf64039659b3ac893b121ea2a9a0b47121f448568d02bae1e4f666852, same-owner-page-coalesce-evidence.tar.gz. Both table byte counts in both arms reconcile exactly.

| Table / arm | Repeats | Bulk-touched | Stable index | End-only index | Unresolved single |
|---|---:|---:|---:|---:|---:|
| Current serial | 112 | 0 | 29 | 74 | 9 |
| Current coalesce | 84 | 0 | 23 | 55 | 6 |
| History serial | 609 | 555 | 6 | 42 | 6 |
| History coalesce | 607 | 558 | 6 | 37 | 6 |

Only 29/112 and 23/84 current repeats meet the conservative stable-endpoint classification. Identical endpoint index metadata does not prove unchanged ownership throughout a trace. Bulk-covered pages are not proven initialization writes. Archived trace is not a new measurement of the cumulative branch; no new COMMIT P99 or SSD physical write improvement claimed. WSL currently lacks accessible mysqld and strace in PATH. New isolated traces, native desktop full validation and same-host cross-project mixed workload remain open.
