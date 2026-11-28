# Compact authenticated health history experiments

2026-11-28. LEADER WSL2, MySQL 8.4.13, Go 1.27.4, GOMAXPROCS=8. Private Unix-socket server, O_DIRECT, 256 MiB buffer pool/redo capacity, both log durability settings 1. Same 960 offered health uploads (64 samples each), 200 SOS, profile readers and login/logout mix. Default business pool, SOS priority enabled; no native history recording or strace in these trials. Each trial gets a disposable schema; host state and dirty-page backlog were not matched. No production schema or settings modified.

## Layout

Text stores the full change JSON in a Base64 AES-GCM envelope. Binary retains the identical full JSON in a compact envelope (0x02, key-ID length, key ID, random nonce, GCM body/tag). Packed uses the same outer envelope but its authenticated plaintext starts with version marker 0x03, optional device flag/varint, epoch varint, canonical sample JSON. Resident ID, revision and sample ID are already authenticated by the change scope and are reconstructed on read. The envelope version and key ID are domain-separated in AAD. Existing text and binary JSON remain readable. Sample reference lookup authenticates packed history before returning the sample. The experiment widens health_change.payload_cipher to MEDIUMBLOB in both arms, only in fixture DDL. No production writer enables binary or packed format.

## Fixed-arrival ABBA

### Text vs binary

| Arm | Cipher B/sample | Data B/sample | Doublewrite B/sample | Redo B/sample | Binlog B/sample | COMMIT digest P99 upper ms | SOS arrival P99 ms | Health arrival P99 ms | Samples/s |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| A1 | 532.64 | 2563.51 | 1443.55 | 1791.10 | 894.36 | 45.709 | 145.167 | 466.262 | 4875.25 |
| B1 | 397.56 | 1969.82 | 1070.97 | 1652.49 | 758.77 | 45.709 | 223.091 | 479.023 | 4827.49 |
| B2 | 397.57 | 2021.15 | 1123.25 | 1644.46 | 758.97 | 36.308 | 128.046 | 468.396 | 4886.68 |
| A2 | 532.63 | 2308.27 | 1220.53 | 1785.30 | 894.47 | 27.542 | 41.345 | 108.223 | 4950.31 |

| Arm | Arrival accounting | Durable history rows |
|---|---|---:|
| A1 | offered=960 completed=947 rejected=0 queue_dropped=13 sos_offered=200 sos_dropped=0 feedback=false | 60608 |
| B1 | offered=960 completed=943 rejected=2 queue_dropped=15 sos_offered=200 sos_dropped=0 feedback=false | 60352 |
| B2 | offered=960 completed=944 rejected=0 queue_dropped=16 sos_offered=200 sos_dropped=0 feedback=false | 60416 |
| A2 | offered=960 completed=960 rejected=0 queue_dropped=0 sos_offered=200 sos_dropped=0 feedback=false | 61440 |

| Metric | A midpoint | B midpoint | B vs A |
|---|---:|---:|---:|
| cipher_per_row | 532.635 | 397.565 | -25.36% |
| commit_p99_upper_ms | 36.626 | 41.008 | +11.97% |
| samples_per_s | 4912.779 | 4857.087 | -1.13% |
| sos_p99_ms | 93.256 | 175.568 | +88.26% |
| health_p99_ms | 287.242 | 473.710 | +64.92% |
| innodb_data_file B/sample | 2435.890 | 1995.484 | -18.08% |
| innodb_dblwr_file B/sample | 1332.041 | 1097.110 | -17.64% |
| innodb_log_file B/sample | 1788.198 | 1648.473 | -7.81% |
| binlog B/sample | 894.413 | 758.866 | -15.15% |

### Binary vs packed

| Arm | Cipher B/sample | Data B/sample | Doublewrite B/sample | Redo B/sample | Binlog B/sample | COMMIT digest P99 upper ms | SOS arrival P99 ms | Health arrival P99 ms | Samples/s |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| A1 | 397.55 | 1997.49 | 1112.72 | 1634.51 | 758.99 | 13.183 | 135.022 | 129.492 | 4898.63 |
| B1 | 252.94 | 1815.54 | 1066.80 | 1492.41 | 613.84 | 12.589 | 26.956 | 110.910 | 4894.00 |
| B2 | 252.96 | 1697.33 | 935.86 | 1477.43 | 613.84 | 31.623 | 218.632 | 486.372 | 4742.34 |
| A2 | 397.57 | 1956.24 | 1057.39 | 1619.76 | 758.77 | 95.499 | 170.570 | 462.341 | 4784.52 |

| Arm | Arrival accounting | Durable history rows |
|---|---|---:|
| A1 | offered=960 completed=958 rejected=2 queue_dropped=0 sos_offered=200 sos_dropped=0 feedback=false | 61312 |
| B1 | offered=960 completed=957 rejected=2 queue_dropped=1 sos_offered=200 sos_dropped=0 feedback=false | 61248 |
| B2 | offered=960 completed=941 rejected=1 queue_dropped=18 sos_offered=200 sos_dropped=0 feedback=false | 60224 |
| A2 | offered=960 completed=943 rejected=1 queue_dropped=16 sos_offered=200 sos_dropped=0 feedback=false | 60352 |

| Metric | A midpoint | B midpoint | B vs A |
|---|---:|---:|---:|
| cipher_per_row | 397.558 | 252.954 | -36.37% |
| commit_p99_upper_ms | 54.341 | 22.106 | -59.32% |
| samples_per_s | 4841.576 | 4818.170 | -0.48% |
| sos_p99_ms | 152.796 | 122.794 | -19.64% |
| health_p99_ms | 295.917 | 298.641 | +0.92% |
| innodb_data_file B/sample | 1976.868 | 1756.433 | -11.15% |
| innodb_dblwr_file B/sample | 1085.055 | 1001.328 | -7.72% |
| innodb_log_file B/sample | 1627.136 | 1484.919 | -8.74% |
| binlog B/sample | 758.879 | 613.842 | -19.11% |

Midpoints are arithmetic means of two independent trial results, not pooled quantiles. File write bytes are MySQL instrumented bytes, normalized by persisted rows; they are not physical SSD bytes. All eight fixtures passed durable success accounting, with no SOS client queue drops. Text to binary reduces bytes but worsens midpoint latency. Packed reduces bytes again; the 59.3% midpoint COMMIT improvement is not stable evidence because A1/A2 differ by more than 7x, and B2 also worsens compared with A1. No production enablement.

## Index experiment

Same 10001 rows per distribution, both indexes present in the same table, `ANALYZE TABLE` persistent InnoDB page counts. Candidate `(old_id,compact_series_key,deleted,sample_start)` uses SHA256 of the same length-delimited byte tuple as Go latestKey; original exact binary predicates remain authoritative. Matched old and candidate latest time query including a trailing-space decoy. Short ASCII: 97 -> 97 pages. Long Unicode: 361 -> 97 pages (-73.13%). No demonstrated benefit for short identities and no write-side ABBA for this index yet. Preserve existing indexes and query-plan gates.

## Encoding microbenchmark

64 history rows per operation, three 300 ms runs, midpoint/median. Text 59084 ns/op, 115474 B/op, 512 allocations; binary 33952 ns/op, 50119 B/op, 448 allocations; packed 29089 ns/op, 40088 B/op, 450 allocations. This isolates history construction/AEAD/argument generation, not end-to-end latency.

## MySQL session wire bytes

64 identical history INSERT rows, transaction rolled back between formats. MySQL session Bytes_received delta (includes identical status query overhead): text 37225 B, binary 28178 B, packed 18779 B. Packed vs text -49.55%; packed vs binary -33.36%. This measures the server-received bytes for the history INSERT, not whole-request network cost.

## Validation and adoption gates

Unit: nonce freshness, wrong scope, corruption, missing key, key rotation, invalid packed header, exact expansion. MySQL: text/binary/packed replay, same-version conflict, immutable reference read, corrupt obsolete history rollback; binary and packed key rotation, byte-safe CAS and authenticated materialization back to text, then schema downgrade. Prototype index Go/SQL hash equivalence and full-byte query equality. Actual fleet migration, full backup/restore rehearsal and stable host/disk workload verification remain required before changing production schema or writers.

## Reproduce

Use disposable MySQL with same settings as prior native pressure report. `RUN_MIXED_SOS_AB=1 MIXED_SOS_AUTH=1 MIXED_FIXED_ARRIVALS=1 MIXED_TRACE_PHASES=1 MIXED_TRACE_SYNC=1 MIXED_SOS_WORKERS=8 YIHE_SOS_PRIORITY=1 MIXED_COMPACT_HISTORY=text|binary|packed` with TEST_MYSQL_DSN. Run `TestMixedSOSLatencyAB` separately in ABBA order. Test-only ALTER, never against production. See the local raw fixture evidence archive.

Raw synthetic fixture evidence retained on LEADER at `~/projects/yihe-commit-tail-evidence-20261128/compact-history-evidence.tar.gz`. SHA256 `226d6debc9d30b23e8a3938d3b3a576043b975b96053c8dc95971455031af506`.
