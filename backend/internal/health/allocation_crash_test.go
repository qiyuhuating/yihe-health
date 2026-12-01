package health

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"yihe-care/internal/db"
	"yihe-care/internal/securestore"
)

const crashRounds = 512
const crashBatch = 128

type allocationWitness struct {
	HistoryHash string
	CurrentHash string
	LatestHash  string
	Count       int
	Current     int
	Cursor      int64
}

func crashSamples(round int) []Sample {
	block, version := (round-1)/8, (round-1)%8+1
	at := time.Date(2026, 10, 22, 12, 0, 0, 0, time.UTC)
	out := make([]Sample, crashBatch)
	for i := range out {
		ts := at.Add(time.Duration(block*crashBatch+i) * time.Second)
		out[i] = Sample{RecordID: fmt.Sprintf("%d:%d", block, i), Source: "watch", SourceDevice: "A", Metric: "heart_rate", Unit: "count/min", Value: Number(float64(60 + (i+version)%31)), Start: ts, End: ts, Version: int64(version)}
	}
	return out
}
func crashSnapshot(t *testing.T, p *db.Database, box *securestore.Box, rounds int) allocationWitness {
	t.Helper()
	ctx := t.Context()
	w := allocationWitness{}
	h := sha256.New()
	var expectedBatch []Sample
	for {
		page, err := ListChanges(ctx, p, 1, w.Cursor, 512, box)
		if err != nil {
			t.Fatal(err)
		}
		for _, raw := range page.Items {
			var r Record
			if err = json.Unmarshal(raw, &r); err != nil {
				t.Fatal(err)
			}
			round, i := w.Count/crashBatch+1, w.Count%crashBatch
			if i == 0 {
				expectedBatch = crashSamples(round)
			}
			expected := expectedBatch[i]
			if r.OldID != 1 || r.Revision <= w.Cursor || r.Sample.RecordID != expected.RecordID || r.Sample.Version != expected.Version || r.Sample.Value == nil || *r.Sample.Value != *expected.Value || !r.Sample.Start.Equal(expected.Start) {
				t.Fatal("unexpected authenticated history event", w.Count, r)
			}
			w.Cursor = r.Revision
			w.Count++
			h.Write(raw)
		}
		if page.NextCursor != w.Cursor {
			t.Fatal("cursor mismatch")
		}
		if !page.HasMore {
			break
		}
	}
	if w.Count != rounds*crashBatch {
		t.Fatalf("history=%d want=%d", w.Count, rounds*crashBatch)
	}
	w.HistoryHash = hex.EncodeToString(h.Sum(nil))
	if err := p.QueryRowContext(ctx, "SELECT COUNT(*) FROM health_sample").Scan(&w.Current); err != nil || w.Current != ((rounds+7)/8)*crashBatch {
		t.Fatal("current count", w.Current, err)
	}
	q := StatisticsQuery{Source: "watch", SourceDevice: "A", Metric: "heart_rate", Semantics: "instant", From: time.Date(2026, 10, 22, 11, 0, 0, 0, time.UTC), To: time.Date(2026, 10, 23, 12, 0, 0, 0, time.UTC)}
	current, _, _, _, err := LoadStatisticsSamples(ctx, p, 1, q, box, true)
	if err != nil || len(current) != w.Current {
		t.Fatal("authenticated current", len(current), err)
	}
	raw, err := json.Marshal(current)
	if err != nil {
		t.Fatal(err)
	}
	w.CurrentHash = Digest(raw)
	latest, err := Latest(ctx, p, 1, box)
	if err != nil || len(latest) != 1 || latest[0].Sample.Version != int64((rounds-1)%8+1) {
		t.Fatal("latest", latest, err)
	}
	raw, err = json.Marshal(latest)
	if err != nil {
		t.Fatal(err)
	}
	w.LatestHash = Digest(raw)
	if err = VerifySampleReferenceIntegrity(ctx, p); err != nil {
		t.Fatal(err)
	}
	return w
}
func crashExtent(t *testing.T, p *db.Database, round int) {
	t.Helper()
	rows, err := p.QueryContext(t.Context(), `SELECT SUBSTRING_INDEX(NAME,'/',-1),FILE_SIZE,ALLOCATED_SIZE,COALESCE(AUTOEXTEND_SIZE,0) FROM information_schema.INNODB_TABLESPACES WHERE NAME IN(CONCAT(DATABASE(),'/health_sample'),CONCAT(DATABASE(),'/health_change')) ORDER BY NAME`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var n string
		var size, allocated, extent uint64
		if err = rows.Scan(&n, &size, &allocated, &extent); err != nil {
			t.Fatal(err)
		}
		t.Logf("CRASH_EXTENT round=%d table=%s bytes=%d allocated=%d extend=%d", round, n, size, allocated, extent)
	}
	if err = rows.Err(); err != nil {
		t.Fatal(err)
	}
}

// Run only under a controller that owns a disposable mysqld child. No signal
// is sent by this test. The witness is written before the controller kills
// that child with an uncommitted health transaction still open.
func TestNativeAllocationCrashRecovery(t *testing.T) {
	mode := os.Getenv("YIHE_ALLOCATION_CRASH_MODE")
	if mode == "" {
		t.Skip("opt-in: requires dedicated crash supervisor")
	}
	root := os.Getenv("YIHE_ALLOCATION_CRASH_ROOT")
	if !filepath.IsAbs(root) || filepath.Base(root) != "allocation-crash" || (mode != "write" && mode != "recover") {
		t.Fatal("invalid crash test scope")
	}
	dsn := "root@unix(" + root + "/mysql.sock)/yihe_crash_probe?parseTime=true"
	p, err := db.OpenMySQL(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	var datadir, schema string
	var init, flush, sync, order uint64
	if err = p.QueryRowContext(t.Context(), "SELECT @@datadir,DATABASE(),@@innodb_extend_and_initialize,@@innodb_flush_log_at_trx_commit,@@sync_binlog,@@binlog_order_commits").Scan(&datadir, &schema, &init, &flush, &sync, &order); err != nil || datadir != root+"/data/" || schema != "yihe_crash_probe" || init != 0 || flush != 1 || sync != 1 || order != 1 {
		t.Fatal("incorrect crash server settings", err)
	}
	box, err := securestore.New(base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{8}, 32)))
	if err != nil {
		t.Fatal(err)
	}
	witnessPath := filepath.Join(root, "witness.json")
	if mode == "recover" {
		raw, err := os.ReadFile(witnessPath)
		if err != nil {
			t.Fatal(err)
		}
		var want allocationWitness
		if err = json.Unmarshal(raw, &want); err != nil {
			t.Fatal(err)
		}
		if got := crashSnapshot(t, p, box, crashRounds); got != want {
			t.Fatalf("recovered witness differs: got=%+v want=%+v", got, want)
		}
		crashExtent(t, p, crashRounds)
		pending := crashSamples(crashRounds + 1)
		if d, err := saveProtectedFixture(t.Context(), p, box, pending); err != nil || d != 0 {
			t.Fatal("retry", d, err)
		}
		if d, err := saveProtectedFixture(t.Context(), p, box, pending); err != nil || d != crashBatch {
			t.Fatal("replay", d, err)
		}
		got := crashSnapshot(t, p, box, crashRounds+1)
		t.Logf("CRASH_RECOVERY verified=%d recovered_current=%d retry=%d replay=%d cursor=%d", want.Count, want.Current, crashBatch, crashBatch, got.Cursor)
		return
	}
	ctx := t.Context()
	if err = db.MigrateMySQL(ctx, p); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"ALTER TABLE health_sample AUTOEXTEND_SIZE=8M", "ALTER TABLE health_change AUTOEXTEND_SIZE=16M", "INSERT INTO oldperson(old_id,name) VALUES(1,'crash fixture')"} {
		if _, err = p.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	crashExtent(t, p, 0)
	for round := 1; round <= crashRounds; round++ {
		if d, err := saveProtectedFixture(ctx, p, box, crashSamples(round)); err != nil || d != 0 {
			t.Fatal("round", round, d, err)
		}
		if round%128 == 0 {
			crashExtent(t, p, round)
		}
	}
	w := crashSnapshot(t, p, box, crashRounds)
	tx, err := p.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	batch, err := PrepareBatch(crashSamples(crashRounds + 1))
	if err != nil {
		t.Fatal(err)
	}
	if _, d, err := batch.SaveProtected(ctx, tx, Owner{OldID: 1}, box); err != nil || d != 0 {
		t.Fatal("uncommitted write", d, err)
	}
	var n int
	if err = p.QueryRowContext(ctx, "SELECT COUNT(*) FROM health_change").Scan(&n); err != nil || n != w.Count {
		t.Fatal("uncommitted visibility", n, err)
	}
	raw, err := json.Marshal(w)
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.OpenFile(witnessPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = file.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err = file.Sync(); err != nil {
		t.Fatal(err)
	}
	if err = file.Close(); err != nil {
		t.Fatal(err)
	}
	// Publish readiness only after the entire witness is durable.
	if err = os.WriteFile(filepath.Join(root, "armed"), []byte("uncommitted transaction open\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Logf("CRASH_ARMED committed=%d pending=%d cursor=%d", w.Count, crashBatch, w.Cursor)
	// The controller terminates mysqld, not this test process.
	waitCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	if _, err = tx.ExecContext(waitCtx, "SELECT SLEEP(45)"); err == nil {
		t.Fatal("server did not crash")
	}
	t.Log("CRASH_CONNECTION_LOST")
}

// The two growth arms use fresh, identically configured isolated instances.
// Their files are measured by the supervisor only after a clean shutdown.
func TestNativeAllocationGrowth(t *testing.T) {
	mode := os.Getenv("YIHE_ALLOCATION_GROWTH")
	if mode == "" {
		t.Skip("opt-in: requires dedicated growth supervisor")
	}
	root := os.Getenv("YIHE_ALLOCATION_CRASH_ROOT")
	if !filepath.IsAbs(root) || (mode != "default" && mode != "allocated") || filepath.Base(root) != "allocation-growth-"+mode {
		t.Fatal("invalid growth scope")
	}
	p, err := db.OpenMySQL(t.Context(), "root@unix("+root+"/mysql.sock)/yihe_crash_probe?parseTime=true")
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	var datadir, schema string
	var init, flush, sync, order, cache uint64
	expectedInit := uint64(1)
	if mode == "allocated" {
		expectedInit = 0
	}
	if err = p.QueryRowContext(t.Context(), "SELECT @@datadir,DATABASE(),@@innodb_extend_and_initialize,@@innodb_flush_log_at_trx_commit,@@sync_binlog,@@binlog_order_commits,@@binlog_cache_size").Scan(&datadir, &schema, &init, &flush, &sync, &order, &cache); err != nil || datadir != root+"/data/" || schema != "yihe_crash_probe" || init != expectedInit || flush != 1 || sync != 1 || order != 1 || cache != 131072 {
		t.Fatal("incorrect growth server settings", err)
	}
	box, err := securestore.New(base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{8}, 32)))
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if err = db.MigrateMySQL(ctx, p); err != nil {
		t.Fatal(err)
	}
	if mode == "allocated" {
		for _, q := range []string{"ALTER TABLE health_sample AUTOEXTEND_SIZE=8M", "ALTER TABLE health_change AUTOEXTEND_SIZE=16M"} {
			if _, err = p.ExecContext(ctx, q); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err = p.ExecContext(ctx, "INSERT INTO oldperson(old_id,name) VALUES(1,'growth fixture')"); err != nil {
		t.Fatal(err)
	}
	crashExtent(t, p, 0)
	started := time.Now()
	for round := 1; round <= crashRounds; round++ {
		if d, err := saveProtectedFixture(ctx, p, box, crashSamples(round)); err != nil || d != 0 {
			t.Fatal("round", round, d, err)
		}
		if round%128 == 0 {
			crashExtent(t, p, round)
		}
	}
	elapsed := time.Since(started)
	got := crashSnapshot(t, p, box, crashRounds)
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, "growth-witness.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	t.Logf("GROWTH_COMPLETE mode=%s events=%d current=%d duration_ms=%.3f", mode, got.Count, got.Current, float64(elapsed)/float64(time.Millisecond))
}
