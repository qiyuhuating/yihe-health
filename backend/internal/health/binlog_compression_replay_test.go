package health

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"yihe-care/internal/db"
	"yihe-care/internal/securestore"
)

// Uses dedicated supervisor-owned source/replay databases. The source writes
// real authenticated history, not synthetic compressible plaintext.
func TestBinlogCompressionReplay(t *testing.T) {
	mode := os.Getenv("YIHE_BINLOG_REPLAY_MODE")
	if mode == "" {
		t.Skip("opt-in: requires private binlog replay supervisor")
	}
	root := os.Getenv("YIHE_ALLOCATION_CRASH_ROOT")
	if !filepath.IsAbs(root) || (mode != "source" && mode != "target") || filepath.Base(root) != "allocation-compression-"+mode {
		t.Fatal("invalid replay scope")
	}
	ctx := t.Context()
	p, err := db.OpenMySQL(ctx, "root@unix("+root+"/mysql.sock)/yihe_crash_probe?parseTime=true")
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	var datadir, schema string
	var compressed, level, flush, sync, order uint64
	if err = p.QueryRowContext(ctx, "SELECT @@datadir,DATABASE(),@@session.binlog_transaction_compression,@@session.binlog_transaction_compression_level_zstd,@@innodb_flush_log_at_trx_commit,@@sync_binlog,@@binlog_order_commits").Scan(&datadir, &schema, &compressed, &level, &flush, &sync, &order); err != nil || datadir != root+"/data/" || schema != "yihe_crash_probe" || flush != 1 || sync != 1 || order != 1 || level != 3 || (mode == "source") != (compressed == 1) {
		t.Fatal("wrong replay server configuration", err)
	}
	box, err := securestore.New(base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{8}, 32)))
	if err != nil {
		t.Fatal(err)
	}
	const rounds = 128
	if mode == "source" {
		if err = db.MigrateMySQL(ctx, p); err != nil {
			t.Fatal(err)
		}
		if _, err = p.ExecContext(ctx, "INSERT INTO oldperson(old_id,name) VALUES(1,'compressed replay fixture')"); err != nil {
			t.Fatal(err)
		}
		for round := 1; round <= rounds; round++ {
			if duplicates, err := saveProtectedFixture(ctx, p, box, crashSamples(round)); err != nil || duplicates != 0 {
				t.Fatal(round, duplicates, err)
			}
		}
		var count, compressedBytes, rawBytes uint64
		if err = p.QueryRowContext(ctx, "SELECT COALESCE(SUM(TRANSACTION_COUNTER),0),COALESCE(SUM(COMPRESSED_BYTES_COUNTER),0),COALESCE(SUM(UNCOMPRESSED_BYTES_COUNTER),0) FROM performance_schema.binary_log_transaction_compression_stats WHERE LOG_TYPE='BINARY' AND COMPRESSION_TYPE='ZSTD'").Scan(&count, &compressedBytes, &rawBytes); err != nil || count < rounds || compressedBytes == 0 || rawBytes == 0 {
			t.Fatal("missing compression evidence", count, err)
		}
		t.Logf("REPLAY_COMPRESSION transactions=%d compressed=%d uncompressed=%d", count, compressedBytes, rawBytes)
	}
	w := crashSnapshot(t, p, box, rounds)
	raw, err := json.Marshal(w)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, "replay-witness.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if mode == "target" {
		source, err := os.ReadFile(filepath.Join(filepath.Dir(root), "allocation-compression-source", "replay-witness.json"))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(raw, source) {
			t.Fatal("replayed witness differs")
		}
		if d, err := saveProtectedFixture(ctx, p, box, crashSamples(rounds)); err != nil || d != crashBatch {
			t.Fatal("replayed version deduplication", d, err)
		}
		if got := crashSnapshot(t, p, box, rounds); got != w {
			t.Fatal("duplicate replay changed authenticated data")
		}
	}
	t.Logf("REPLAY_WITNESS mode=%s history=%d current=%d cursor=%d", mode, w.Count, w.Current, w.Cursor)
}
