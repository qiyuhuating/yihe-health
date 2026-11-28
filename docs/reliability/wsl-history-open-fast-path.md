# Authenticated health history decoding fast path

2026-11-28, LEADER WSL2, AMD Ryzen AI 9 H 365, Go 1.27.4 and isolated MySQL 8.4.13. Base c223b85.

## Implementation and invariants

Recognize the exact canonical history writer layout after AEAD authentication. Check the byte-exact sample ID, owner and revision, canonical integer fields, JSON object boundaries and JSON validity. Return a capacity-limited view into the authenticated plaintext rather than copying a RawMessage from an outer structure. Scratch results are valid until next scratch use, as in existing direct sample opens; consumers either decode synchronously or discard, and conflict comparison with nil scratch retains owned plaintext. Noncanonical field order, duplicates, escaped header fields, unusual numbers and large samples fall back to encoding/json. The conservative 10000-byte fast-path limit preserves the standard decoder nesting budget including the wrapper. Remove the redundant full-record json.Valid pass for text envelopes; both parser paths validate the record. Compact and packed formats retain the original authenticated reader. No change to envelope, key selection, random nonce, stored format, schema or revision assignment. Construct the change scope in one stack-buffer append sequence, byte-for-byte equal to previous formatting. No speculative authentication of stored values outside the owner lock.

## Microbenchmark

Three 300ms runs per arm, same authenticated canonical sample and keyring, old decoder reconstructs the original scope and performs full validation plus general JSON decoding; new calls the production OpenSample path. Median of three measurements, not pooled.

| Path | Old ns/op | New ns/op | Old B/op | New B/op | Old allocs/op | New allocs/op |
|---|---:|---:|---:|---:|---:|---:|
| Owned plaintext | 1943 | 934.2 | 993 | 704 | 6 | 4 |
| Reused scratch | 1816 | 790.1 | 576 | 288 | 5 | 3 |

Elapsed improvements 51.92% and 56.49%, respectively. This is an isolated authenticated-history read, not a whole-request CPU or throughput estimate.

## Actual durable revision-write ABBA

Original and candidate binaries built from the same codebase except these production changes (hashes archived). GOMAXPROCS=8; fresh disposable fixture for each arm, 128 preexisting records; 48 timed batches of corrections per arm. Real transaction, authenticated prior ciphertext, append history, current reference, latest projection, committed owner revision; verify exact durable sample/history row counts. Full Redo and Binlog durability 1/1, ordered commits, default storage settings, compression off. No test of tail latency here: Go benchmark reports average whole-operation duration.

| Arm | ns/op | B/op | allocs/op |
|---|---:|---:|---:|
| A1 | 23415565 | 716076 | 4614 |
| B1 | 22006359 | 666712 | 3877 |
| B2 | 22620871 | 666505 | 3878 |
| A2 | 29431286 | 710075 | 4598 |

Means: 26.4234255 -> 22.313615 ms (-15.554%); 713075.5 -> 666608.5 B/op (-6.516%); 4606 -> 3877.5 allocs/op (-15.816%). Both B means lower than both A means; uncontrolled host fluctuations remain. Each arm verifies 6272 durable history rows and 128 current rows (49 batches including setup). Retain production improvement because allocation and isolated parser cost also improve independently of disk timing.

## Correctness and scope

Differential tests against encoding/json for canonical and alternate records, malformed input, duplicate fields, wrong identity, depth limit, scratch lifetime, single-key and versioned keyring envelopes; wrong owner/revision and authenticated invalid JSON rejected. Scope parity including signed integer extrema and large identifiers. Five-second differential fuzz run: 85429 executions, PASS. Six actual MySQL integration regressions pass (compact history, daily reuse, maintenance roundtrip, single-cipher history reference, latest reference, obsolete ciphertext authentication). Latest-reference optional restore drill not enabled. Health, securestore, handlers unit tests pass without DSN. Isolated server stopped; original settings unchanged. No full mixed SOS ABBA, full CI, or remote push this round. No daily set SQL activation, no other background task changes, no new Group Commit scheduling. To move authentication outside a write lock safely, any speculative authentication must be bound to the same locked row version and exact ciphertext; do not add redundant queries absent measured benefit. Keep rare-tail reporting unchanged.

Raw evidence: `~/projects/yihe-commit-tail-evidence-20261128/history-open-fast-path-evidence.tar.gz`, SHA256 `8315c86afcc134641d364c98c7ce73f2c59b349ff3a47de1d3ce67704df50ca5`.
