# Owner clock publication and same-owner grouping

Cumulative baseline 54bcdc9. Windows amd64, Ryzen AI 9 H 365, Go 1.27.4, disposable MySQL 8.4.13 loopback port 33487, 256 MiB buffer pool and redo capacity, full durability (innodb_flush_log_at_trx_commit=1, sync_binlog=1), ordered commits and doublewrite enabled. No production database, schema, or default configuration changed.

## Owner clock

Keep the owner row locked throughout the caller transaction. Allocate revision numbers in memory using the existing durable global allocator when needed. Publish the committed cursor and optional next reserved range with one UPDATE after sample/history/latest DML. No committed cursor becomes visible early; rollback undoes the global allocation and all row modifications. Preserve initial revision for postcommit statistics range and global allocator lock ordering. The trace stage health_revision_refill now includes the regular owner publication; compare the combined reserve/refill time rather than individual stage timing across source revisions.

The existing tail reservation integration fixture, with session status counters on one connection, measured 3 UPDATE statements before and 2 after for the same boundary-crossing prefetch (two owner updates become one, one global update remains). Ordinary batches still update the owner once. This is a statement count, not a direct physical page or fsync measurement. No revision index removed. Existing historical read-plan evidence shows removal of idx_health_owner increases dense-window row lookups and sorting, so preserve it until an alternative meets actual read and write gates.

Actual MySQL tests passed: batch intermediate history and conflict rollback, owner range refill with statement cache 0/32, tail range rollback/reapply and independent owner progress while global lock held, safe revision bound and damaged high-water mark protection, concurrent first use, independent owner commits.

## Same-owner grouping ABBA after owner clock change

Both arms use original production TEXT history, independent latest payload, existing indexes and the same source. A disables grouping; B enables existing adaptive grouping with no formation wait. Eight producers offer 40 bursts of three signed 64-sample uploads (960 uploads) and 200 SOS plus real login/profile load per trial. Physical accounting includes initial and final dirty-page drain. No other concurrent test builds during timed workload.

| Arm | Groups | Health success | Health commit boundaries | Durable history | COMMIT P99 upper ms | SOS P99 ms | Health P99 ms | Events/s |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| A1 | 0 | 960 | 960 | 61440 | 17.378 | 30.5927 | 64.155 | 4903.03 |
| B1 | 179 | 959 | 780 | 61312 | 21.878 | 41.4325 | 98.3361 | 5000.40 |
| B2 | 165 | 960 | 795 | 61440 | 21.878 | 35.4174 | 119.5131 | 4979.09 |
| A2 | 0 | 959 | 959 | 61376 | 20.893 | 26.4973 | 162.0712 | 4941.89 |

Health commit boundaries calculated from successful logical health requests minus actual successful grouped commits; not total server commits or physical fsyncs. Both groups have 1919 successful health uploads and one admission reject; B1 also has 64 duplicate samples and one fallback. All 800 SOS succeeded; no client queue drops. Both B SOS P99 below 50 ms, but both B COMMIT P99 upper bounds exceed both A and both SOS tails increase. Retain existing group default OFF.

| Arm | Data B/event | Doublewrite B/event | Redo B/event | Binlog B/event | Current ibd B/event | History ibd B/event |
|---|---:|---:|---:|---:|---:|---:|
| A1 | 2745.87 | 1654.40 | 1726.86 | 913.01 | 198.67 | 1689.60 |
| B1 | 2591.27 | 1497.52 | 1526.35 | 853.00 | 192.94 | 1683.77 |
| B2 | 2712.00 | 1620.53 | 1562.83 | 857.77 | 190.13 | 1684.00 |
| A2 | 2825.34 | 1732.74 | 1692.97 | 913.02 | 195.14 | 1691.09 |

Midpoints are means of individual arm metrics, not pooled percentiles: data -4.81%, doublewrite -7.94%, redo -9.67%, binlog -6.31%, current ibd -2.73%. Health commit boundaries 1919 -> 1575 (-17.93%). Complete MySQL instrumented file bytes, normalized by durable history events, not SSD physical write bytes or exact repeat page attribution. COMMIT upper mean 19.1355 -> 21.878 ms (+14.33%), SOS P99 mean 28.545 -> 38.42495 ms (+34.61%). Mixed result compares grouping, not the new clock implementation against old clock.

Actual signed HTTP group test passed: independent signed nonces and cursors, conflict and duplicate isolation, precommit connection failure, server COMMIT OK lost on wire (both HTTP 503; history/nonces retained, fresh nonce retry idempotent), atomic nonce collision rollback, signed SOS arriving during group preflight causes decline before DML. Reserved SOS pool and priority during ordinary pool checkout passed.

Reproduce with TEST_MYSQL_DSN on exclusive disposable server, RUN_MIXED_SOS_AB=1, MIXED_FIXED_ARRIVALS=1, MIXED_SOS_AUTH=1, MIXED_SOS_WORKERS=8, YIHE_SOS_PRIORITY=1, MIXED_PHYSICAL_WRITE=1, MIXED_SOS_WARM_LATEST=1, MIXED_GROUP_BURSTS=1, YIHE_HEALTH_GROUP_ADAPTIVE=1, HEALTH_LATE_DEVICE_LOCK=0; toggle YIHE_HEALTH_GROUP=0/1 and run go test ./internal/handlers -run '^TestMixedSOSLatencyAB$' -count=1 -v. No artificial commit wait, no durability relaxation. Stable COMMIT P99 improvement, native repeated page attribution for this revision, full remote CI and same-host cross-project comparison remain unverified.
