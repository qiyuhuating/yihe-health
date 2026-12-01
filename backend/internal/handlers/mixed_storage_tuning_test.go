package handlers

import (
	"database/sql"
	"encoding/json"
	"os"
	"testing"
	"time"
)

type storageTuningCounters struct {
	CacheFileInstrumented   bool
	CompressionTransactions uint64
	CompressionBytes        uint64
	UncompressedBytes       uint64
	CacheUse                uint64
	CacheDisk               uint64
	BinlogMisc              uint64
	BinlogCacheFileWrites   uint64
	BinlogCacheFileBytes    uint64
}

func checkMixedStorageTuning(t *testing.T, db *sql.DB, fixed, burst bool) string {
	t.Helper()
	arm := os.Getenv("MIXED_STORAGE_TUNING")
	if arm == "" {
		return ""
	}
	if !fixed || !burst || os.Getenv("MIXED_STORAGE_ROOT") == "" {
		t.Fatal("storage tuning requires isolated fixed burst workload")
	}
	var datadir string
	var initialize, cache, flush, sync, order, delay, threshold uint64
	if err := db.QueryRowContext(t.Context(), "SELECT @@datadir,@@innodb_extend_and_initialize,@@binlog_cache_size,@@innodb_flush_log_at_trx_commit,@@sync_binlog,@@binlog_order_commits,@@binlog_group_commit_sync_delay,@@binlog_group_commit_sync_no_delay_count").Scan(&datadir, &initialize, &cache, &flush, &sync, &order, &delay, &threshold); err != nil {
		t.Fatal(err)
	}
	if datadir != os.Getenv("MIXED_STORAGE_ROOT")+"/data/" || flush != 1 || sync != 1 || order != 1 {
		t.Fatal("wrong isolated server or durability settings")
	}
	expectedInit, expectedCache, expectedDelay, expectedThreshold := uint64(1), uint64(32768), uint64(0), uint64(0)
	switch arm {
	case "baseline":
	case "allocate":
		expectedInit = 0
	case "cache":
		expectedCache = 131072
	case "combined":
		expectedInit = 0
		expectedCache = 131072
	case "delay":
		expectedInit = 0
		expectedCache = 131072
		expectedDelay = 100
		expectedThreshold = 4
	default:
		t.Fatal("unknown storage tuning arm")
	}
	if mode := os.Getenv("MIXED_GROUP_MICRO_DELAY"); mode != "" {
		if arm != "combined" || os.Getenv("MIXED_STORAGE_PREALLOCATE") != "reserve" || (mode != "on" && mode != "off") {
			t.Fatal("micro delay requires reserved combined fixture")
		}
		if mode == "on" {
			expectedDelay, expectedThreshold = 25, 4
		}
	}
	if initialize != expectedInit || cache != expectedCache || delay != expectedDelay || threshold != expectedThreshold {
		t.Fatalf("unexpected settings init=%d cache=%d delay=%d threshold=%d", initialize, cache, delay, threshold)
	}
	if mode := os.Getenv("MIXED_BINLOG_COMPRESSION"); mode != "" {
		var compressed, level uint64
		if err := db.QueryRowContext(t.Context(), "SELECT @@session.binlog_transaction_compression,@@session.binlog_transaction_compression_level_zstd").Scan(&compressed, &level); err != nil {
			t.Fatal(err)
		}
		if arm != "combined" || os.Getenv("MIXED_STORAGE_PREALLOCATE") != "reserve" || level != 3 || (mode != "on" && mode != "off") || (mode == "on") != (compressed == 1) {
			t.Fatal("invalid compression comparison")
		}
		t.Logf("MIXED_COMPRESSION mode=%s enabled=%d level=%d", mode, compressed, level)
	}
	if mode := os.Getenv("MIXED_REDO_WRITER"); mode != "" {
		var writer, threads, writeAhead uint64
		var doublewrite string
		if err := db.QueryRowContext(t.Context(), "SELECT @@innodb_log_writer_threads,@@innodb_thread_concurrency,@@innodb_log_write_ahead_size,@@innodb_doublewrite").Scan(&writer, &threads, &writeAhead, &doublewrite); err != nil {
			t.Fatal(err)
		}
		if arm != "combined" || os.Getenv("MIXED_STORAGE_PREALLOCATE") != "reserve" || threads != 0 || doublewrite != "ON" || (mode != "on" && mode != "off") || (mode == "on") != (writer == 1) {
			t.Fatal("invalid redo writer comparison")
		}
		t.Logf("MIXED_REDO_WRITER mode=%s writer=%d concurrency=%d write_ahead=%d doublewrite=%s", mode, writer, threads, writeAhead, doublewrite)
	}
	t.Logf("MIXED_STORAGE_SETTINGS arm=%s initialize=%d cache=%d delay=%d threshold=%d flush=%d sync=%d order=%d", arm, initialize, cache, delay, threshold, flush, sync, order)
	return arm
}
func readStorageTuningCounters(t *testing.T, db *sql.DB, arm string) storageTuningCounters {
	t.Helper()
	if arm == "" {
		return storageTuningCounters{}
	}
	var c storageTuningCounters
	var enabled string
	if err := db.QueryRowContext(t.Context(), "SELECT ENABLED FROM performance_schema.setup_instruments WHERE NAME='wait/io/file/sql/binlog_cache'").Scan(&enabled); err != nil {
		t.Fatal(err)
	}
	c.CacheFileInstrumented = enabled == "YES"
	if os.Getenv("MIXED_BINLOG_COMPRESSION") != "" {
		if err := db.QueryRowContext(t.Context(), "SELECT COALESCE(SUM(TRANSACTION_COUNTER),0),COALESCE(SUM(COMPRESSED_BYTES_COUNTER),0),COALESCE(SUM(UNCOMPRESSED_BYTES_COUNTER),0) FROM performance_schema.binary_log_transaction_compression_stats WHERE LOG_TYPE='BINARY' AND COMPRESSION_TYPE='ZSTD'").Scan(&c.CompressionTransactions, &c.CompressionBytes, &c.UncompressedBytes); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.QueryRowContext(t.Context(), `SELECT CAST(MAX(CASE WHEN VARIABLE_NAME='Binlog_cache_use' THEN VARIABLE_VALUE END) AS UNSIGNED),CAST(MAX(CASE WHEN VARIABLE_NAME='Binlog_cache_disk_use' THEN VARIABLE_VALUE END) AS UNSIGNED) FROM performance_schema.global_status WHERE VARIABLE_NAME IN ('Binlog_cache_use','Binlog_cache_disk_use')`).Scan(&c.CacheUse, &c.CacheDisk); err != nil {
		t.Fatal(err)
	}
	// COUNT_MISC includes sync and other file operations; report it as misc,
	// not a native fsync count. Exact sync counts require parent-event trace.
	if err := db.QueryRowContext(t.Context(), `SELECT COALESCE(SUM(CASE WHEN EVENT_NAME='wait/io/file/sql/binlog' THEN COUNT_MISC END),0),COALESCE(SUM(CASE WHEN EVENT_NAME='wait/io/file/sql/binlog_cache' THEN COUNT_WRITE END),0),COALESCE(SUM(CASE WHEN EVENT_NAME='wait/io/file/sql/binlog_cache' THEN SUM_NUMBER_OF_BYTES_WRITE END),0) FROM performance_schema.file_summary_by_event_name WHERE EVENT_NAME IN ('wait/io/file/sql/binlog','wait/io/file/sql/binlog_cache')`).Scan(&c.BinlogMisc, &c.BinlogCacheFileWrites, &c.BinlogCacheFileBytes); err != nil {
		t.Fatal(err)
	}
	return c
}
func logStorageTuningCounters(t *testing.T, arm string, a, b storageTuningCounters) {
	t.Helper()
	if arm == "" {
		return
	}
	if a.CacheFileInstrumented != b.CacheFileInstrumented {
		t.Fatal("cache instrumentation changed during run")
	}
	if b.CacheUse < a.CacheUse || b.CacheDisk < a.CacheDisk || b.BinlogMisc < a.BinlogMisc || b.BinlogCacheFileWrites < a.BinlogCacheFileWrites || b.BinlogCacheFileBytes < a.BinlogCacheFileBytes {
		t.Fatal("storage counters reset")
	}
	if mode := os.Getenv("MIXED_BINLOG_COMPRESSION"); mode != "" {
		if b.CompressionTransactions < a.CompressionTransactions || b.CompressionBytes < a.CompressionBytes || b.UncompressedBytes < a.UncompressedBytes {
			t.Fatal("compression counters reset")
		}
		n := b.CompressionTransactions - a.CompressionTransactions
		if (mode == "on") != (n > 0) {
			t.Fatal("compression counters do not match requested mode")
		}
		t.Logf("MIXED_COMPRESSION_COUNTERS transactions=%d compressed=%d uncompressed=%d", n, b.CompressionBytes-a.CompressionBytes, b.UncompressedBytes-a.UncompressedBytes)
	}
	t.Logf("MIXED_STORAGE_COUNTERS arm=%s cache_use=%d cache_disk=%d binlog_misc=%d cache_file_instrumented=%t cache_writes=%d cache_bytes=%d", arm, b.CacheUse-a.CacheUse, b.CacheDisk-a.CacheDisk, b.BinlogMisc-a.BinlogMisc, a.CacheFileInstrumented, b.BinlogCacheFileWrites-a.BinlogCacheFileWrites, b.BinlogCacheFileBytes-a.BinlogCacheFileBytes)
}

// The fixture is empty and exclusive. This experiment is intentionally not
// an online maintenance action. Charge the rebuild and deferred writes
// separately from traffic, and preserve the original extension granularity.
func prepareMixedStorageReserve(t *testing.T, db *sql.DB, arm, extent string, physical bool) {
	t.Helper()
	mode := os.Getenv("MIXED_STORAGE_PREALLOCATE")
	if mode == "" {
		return
	}
	if arm != "combined" || extent != "large" || (mode != "base" && mode != "reserve") || (!physical && os.Getenv("MIXED_ENGINE_DETAIL") != "1") {
		t.Fatal("reserve requires original isolated combined fixture")
	}
	var count int
	if err := db.QueryRowContext(t.Context(), "SELECT (SELECT COUNT(*) FROM health_sample)+(SELECT COUNT(*) FROM health_change)").Scan(&count); err != nil || count != 0 {
		t.Fatal("reserve requires empty fixture", err)
	}
	mixedPhysicalDrain(t, db, "before_reserve")
	before := readMixedDBSnapshot(t, db)
	started := time.Now()
	if mode == "reserve" {
		for _, q := range []string{"ALTER TABLE health_sample FORCE, AUTOEXTEND_SIZE=8M", "ALTER TABLE health_change FORCE, AUTOEXTEND_SIZE=64M", "ALTER TABLE health_change AUTOEXTEND_SIZE=16M"} {
			if _, err := db.ExecContext(t.Context(), q); err != nil {
				t.Fatal(err)
			}
		}
		for _, spec := range []struct {
			table string
			min   uint64
		}{{"health_sample", 8 << 20}, {"health_change", 64 << 20}} {
			var size uint64
			if err := db.QueryRowContext(t.Context(), "SELECT FILE_SIZE FROM information_schema.INNODB_TABLESPACES WHERE NAME=CONCAT(DATABASE(),'/',?)", spec.table).Scan(&size); err != nil || size < spec.min {
				t.Fatal("reserve insufficient", spec.table, size, err)
			}
		}
	}
	ddlMS := float64(time.Since(started)) / float64(time.Millisecond)
	mixedPhysicalDrain(t, db, "after_reserve")
	after := readMixedDBSnapshot(t, db)
	raw, err := json.Marshal(map[string]any{"mode": mode, "ddl_ms": ddlMS, "maintenance_ms": float64(time.Since(started)) / float64(time.Millisecond), "complete": after.delta(before)})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("MIXED_RESERVE %s", raw)
}
