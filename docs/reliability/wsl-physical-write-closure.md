# Complete dirty-page accounting and hybrid series index (2026-11-28)

Native WSL2, MySQL 8.4.13, Go 1.27.4, exclusive disposable server. 8 health writers, 960 offered uploads of 64 samples, 200 SOS arrivals, mixed auth, warm latest, packed slab. Both durability settings 1; doublewrite and O_DIRECT enabled. Initial and final dirty pages and pending data writes/fsyncs zero. Temporarily drain outside traffic only, restore original dirty-page thresholds before traffic. File-operation counters are MySQL bytes, not block-device/NAND bytes. COMMIT P99 is digest histogram bucket upper bound, not a pooled exact percentile. Rates below are means of two trial metrics, normalized by persisted health rows; rejected/dropped requests separately accounted. No production flags enabled.

## Latest reference only: ABBA

| Metric | Independent latest | Latest reference | Change |
|---|---:|---:|---:|
| Traffic data B/sample | 1560.47 | 1612.40 | +3.33% |
| Traffic doublewrite B/sample | 798.86 | 854.02 | +6.90% |
| Deferred data B/sample | 321.28 | 292.07 | -9.09% |
| Deferred doublewrite B/sample | 321.28 | 292.07 | -9.09% |
| Complete data B/sample | 1881.75 | 1904.47 | +1.21% |
| Complete doublewrite B/sample | 1120.14 | 1146.09 | +2.32% |
| Complete redo B/sample | 1518.75 | 1484.97 | -2.22% |
| Complete binlog B/sample | 629.24 | 618.79 | -1.66% |
| COMMIT P99 upper ms | 26.078 | 28.986 | +11.15% |

End-of-traffic dirty pages A1/B1/B2/A2: 1248/1235/947/1142. Per-trial COMMIT P99 upper ms: 15.849/19.953/38.019/36.308. SOS drops 0/0/1/2. Data/Doublewrite rebound narrows substantially when deferred flush work is included; the residual is not established as causal. Earlier large tail improvement did not reproduce. Retain reference as experiment only.

## Hybrid series index

Short exact tuple: tag 0 plus length-prefixed bytes, at most 32 bytes. Long tuple: tag 1 plus SHA-256 of existing length-prefixed tuple. SQL and Go encoders match; full exact binary predicates remain. No production migration. For 10,000 rows:

| Distribution | Original pages | Fixed hash pages | Hybrid pages |
|---|---:|---:|---:|
| Short | 97 | 97 | 97 |
| 50/50 | 163 | 97 | 97 |
| Long | 293 | 97 | 97 |

Native SQL/Go equality, tuple boundary and trailing-byte distinction, exact statistics/daily/latest fallback passed. Hybrid has no measured page advantage over fixed digest. For the mixed fixed-arrival ABBA, all arms use packed slab and latest refs, same binary, four short and four long source identities; actual device authentication identity unchanged.

| Complete metric | Original index | Hybrid | Change |
|---|---:|---:|---:|
| Data B/sample | 2139.34 | 2186.52 | +2.21% |
| Doublewrite B/sample | 1303.95 | 1368.01 | +4.91% |
| Redo B/sample | 1663.96 | 1729.96 | +3.97% |
| Binlog B/sample | 864.63 | 930.76 | +7.65% |
| COMMIT P99 upper ms | 20.582 | 13.183 | -35.95% |
| SOS P99 ms | 444.692 | 87.352 | -80.36% |
| Samples/s | 4859.96 | 4991.00 | +2.70% |

COMMIT P99 upper ms A1/B1/B2/A2: 10.965/13.183/13.183/30.200. SOS drops 0/0/0/4. Baseline variability precludes stable tail attribution. Reject hybrid as physical-write optimization under current FULL row image. A separate native mysqlbinlog probe of identical single-row UPDATE with/without indexed virtual 33-byte generated column shows 525 versus 598 bytes (+73); unchanged virtual value is present in both WHERE and SET row images. This verifies an extra log cost mechanism (not an exact decomposition of production workload). Do not change row image or replication semantics to hide this cost.

## Acceptance and limitations

Combined experimental schema: write two legacy rows, widen ciphertext to BLOB, install hybrid index, write packed slab and latest refs, replay all 128 samples, verify full authenticated history, 2 latest records, 128 statistics results. Logical dump 237,289 bytes restored to independent empty fixture; data identical; index rollback preserves data. Existing sample/latest reference maintenance and authenticated standalone envelope materialization, corruption rejection and latest fallback, compact and latest key rotation pass. Latest reference restore drill 115,168 bytes, four history records. No production migration, no host power-cut or crash-recovery experiment, no full production CI. First mixed fixture correctly rejected mismatched authenticated device source, replaced by source-length variation. Second setup caught transient dirty page; drain now waits for stable zero for 200ms with 30s timeout. Both failed attempts excluded from comparison and retained in evidence. First latest-reference physical ABBA used prior drain check, hybrid run used stable-zero version. No production writer change; no benchmark performed with an altered durability setting.

Evidence: `~/projects/yihe-commit-tail-evidence-20261128/physical-write-hybrid-evidence.tar.gz`, SHA256 `d65b6f1276ff00bd76b106be6946ef471dec4d9f64b82fe4abff7604b62ab5fd`.
