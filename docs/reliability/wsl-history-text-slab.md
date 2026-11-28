# Bounded text history encryption slab

2026-11-28. LEADER WSL2, Go 1.27.4, MySQL 8.4.13. Base 4f32c03.

## Implementation

The existing text format remains authoritative. For batches of at least four events whose conservative encoded capacity fits the existing 256 KiB maximum history-buffer tier, construct each canonical history JSON in one reusable private plaintext buffer, seal into a reusable AEAD scratch buffer, and append its Base64 text envelope directly into a bounded shared ciphertext slab. Each SQL argument views a distinct capacity-limited span. Every event has its own fresh random nonce, unchanged AAD, original text prefix and keyring format. No ciphertext compression or schema change. The SQL driver receives ASCII envelope bytes, preserving the stored text. Synchronous Exec consumes the spans before the existing buffer release; pooled buffers are zeroed. The private plaintext buffer is cleared. Small and oversized batches retain independent envelope allocation. The experimental binary and packed formats are unchanged. The new append API requires separate caller-owned destination, plaintext and scratch storage.

## Encoding microbenchmark

64 records, three 500 ms runs per binary, median; original and candidate binaries built on the same baseline except these changes.

| Metric | Old | Candidate |
|---|---:|---:|
| ns/op | 68471 | 38165 |
| B/op | 115313 | 16182 |
| allocs/op | 448 | 258 |
| cipher bytes/sample | 528.9 | 528.9 |

Time -44.26%, allocated bytes -85.97%, allocation count -42.41%. This is encoding only, not total transaction speed.

## Durable-write ABBA, separate fixtures

128 samples/batch, 48 timed batches per mode per arm, original and candidate binaries, GOMAXPROCS=8. Full 1/1 durability, ordered commits, compression off.

| Arm | Fresh ns/op | Fresh B/op | Fresh allocs/op | Revision ns/op | Revision B/op | Revision allocs/op |
|---|---:|---:|---:|---:|---:|---:|
| A1 | 31825655 | 558214 | 3112 | 28053225 | 666183 | 3878 |
| B1 | 31796733 | 369215 | 2600 | 26854818 | 474857 | 3364 |
| B2 | 32348049 | 361203 | 2599 | 27469878 | 491509 | 3366 |
| A2 | 19582284 | 553015 | 3111 | 17469328 | 663853 | 3877 |

Fresh allocated bytes 555614.5 -> 365209 (-34.27%); revision 665018 -> 483183 (-27.34%). Mean wall time regressed 24.77% and 19.34%, respectively, with much faster A2. Retain all results.

## Same-fixture ABBA/BAAB

One fixture per mode, 128 records per batch, 16 batches/arm, eight alternating arms per mode. Measure complete transaction wall time, history encoding and history INSERT separately with existing transaction trace. No artificial waiting. Each mode includes 128 measured batches and one initial batch. At completion authenticate every history row, verify its identity and current reference count.

| Metric | Old mean ms | Candidate mean ms | Change |
|---|---:|---:|---:|
| Fresh total | 19.281640 | 12.520746 | -35.064% |
| Fresh encode | 0.174060 | 0.105546 | -39.362% |
| Fresh insert | 3.592451 | 1.520709 | -57.669% |
| Revision total | 16.187136 | 13.670586 | -15.547% |
| Revision encode | 0.162941 | 0.103307 | -36.599% |
| Revision insert | 3.550221 | 1.534149 | -56.787% |

A1 is a slow SQL window in both modes. Sensitivity only, excluding A1 from baseline: fresh total -13.326%, revision total -0.023%, fresh encoding -36.825%, revision encoding -36.514%, fresh insert -7.327%, revision insert +2.341%. Do not interpret the full wall-time improvement as causal; first ABBA unfavorable and host variability remains. Retain production slab based on deterministic allocation savings, consistent encoding gains and same-fixture results. No mixed SOS or full CI acceptance this round.

## Correctness and scope

Text append interoperability for single key/keyring; independent random nonces and bounded spans, wrong scope and tampering rejected, adjacent envelope intact. Six targeted MySQL integration tests pass: batch publication rollback/stale, daily reuse, history wire bytes, maintenance roundtrip, history reference, obsolete-row authentication. Wire test confirms text bytes accepted by MySQL and existing binary/packed comparison. Same-fixture runs verify 16,512 authenticated history events per mode (33,024 total), 16,512 fresh current references and 128 revision current references. Health/securestore/handlers unit suites pass. Isolated server verified original parameters and stopped. No remote push. No identity digest, post-commit projection, background writes or Group Commit changes this round.

Raw evidence: `~/projects/yihe-commit-tail-evidence-20261128/history-text-slab-evidence.tar.gz`, SHA256 `ca650e8b337ea63dfc61f91f693fafbca0a27ff8fdee80d4e365c48a3c43d9b0`.
