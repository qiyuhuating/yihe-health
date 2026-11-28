# Reusable AAD and batch SQL argument boxing

2026-11-28. LEADER WSL2, Go 1.27.4, isolated MySQL 8.4.13. Base b84b63e.

## Accepted implementation

AppendEncodedBytesAAD accepts a private byte slice, appending the active key ID into spare capacity. Original scope bytes are unchanged; scope must not alias plaintext, destination or ciphertext scratch. Existing string API remains available. Bounded history slab reuses one 160-byte AAD buffer, calls the same AEAD and Base64 encoder, and boxes JSON NULL once. Each envelope uses its own random nonce. Current sample SQL reuses the immutable history-reference marker and consecutive equal source/device/metric/semantics parameter boxes. Plaintext and experimental existing-row UPDATE paths preserve their previous JSON/SQL NULL behavior. No driver fork, unsafe conversion, key format, schema or transaction change.

## Encoding microbenchmark

64 records, three 500ms measurements per binary, medians. Previous 37455 ns/op, 16198 B/op, 258 allocs/op. Candidate 33458 ns/op, 4039 B/op, 131 allocs/op. Changes -10.67%, -75.06%, -49.22%. Both 528.9 cipher bytes/sample. Identity suffix experiment is not involved in this timed path.

## Durable-write ABBA

128 records per batch, 48 timed batches per mode per arm. Full 1/1 durability, ordered commits, compression OFF. Candidate includes the subsequently rejected metric-suffix experiment; do not present its wall times as a final-code comparison.

| Arm | Fresh ns/op | Fresh B/op | Fresh allocs/op | Revision ns/op | Revision B/op | Revision allocs/op |
|---|---:|---:|---:|---:|---:|---:|
| A1 | 50934515 | 374712 | 2600 | 39788071 | 477295 | 3364 |
| B1 | 49482477 | 324065 | 1581 | 39273639 | 444670 | 2346 |
| B2 | 25600478 | 322881 | 1580 | 22104814 | 448879 | 2346 |
| A2 | 28033695 | 375697 | 2600 | 22388361 | 482106 | 3365 |

Fresh mean -4.92% time, -13.79% allocation bytes, -39.21% allocation count; revision -1.28%, -6.86%, -30.27%. Host timing varies substantially; independent allocation evidence is stronger than elapsed time. All durable row counts reconcile.

## Identity experiment and final acceptance

Overlay uses exact base identity.go while sharing the new test/benchmark. Median 128-record homogeneous metric identity 15077 -> 14891 ns; alternating metrics 15622 -> 16070 ns; both 8192 B and 128 allocations. No meaningful improvement. Restore exact original identity.go; retain parity test and benchmark. SHA-256 algorithm and identities unchanged.

Final accepted code (without identity experiment) rerun for 32 timed batches per mode: fresh 63838570 ns/op, 318541 B/op, 1578 allocs/op; revision 42104409 ns/op, 453694 B/op, 2342 allocs/op. These are independent confirmation of low allocations and exact durable counts, not a paired wall-time gain. The final run was slower than earlier baseline means, so no claim of improved overall transaction latency. Five candidate MySQL regressions passed. Final protected history reference, obsolete row authentication, independent envelopes and identity parity tests pass. AAD keyring compatibility, scope bytes unchanged and wrong scope rejection covered. Health, securestore and handlers unit suites pass. Isolated server restored/stopped. No full mixed SOS ABBA, CI or push; no post-commit projection, decode, background or group commit changes. Rare-tail reporting unchanged.

Raw evidence: `~/projects/yihe-commit-tail-evidence-20261128/history-aad-sql-arguments-evidence.tar.gz`, SHA256 `3f92d33686aa6e26c7d5c5ae0463a1db298075f719c0731107e6f3a88fc533bb`.
