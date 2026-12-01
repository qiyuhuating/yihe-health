package handlers

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	"yihe-care/internal/db/dbtest"
	"yihe-care/internal/devicecredential"
	"yihe-care/internal/health"
)

// Storage-only experiment: two already queued, independently validated uploads
// for exactly one authenticated device/binding. No queue timer or HTTP ack.
// Production would need separate signed nonce checks, failure isolation, SOS
// admission and commit-unknown retry handling before using this path.
func TestSameOwnerPageCoalesceMySQL(t *testing.T) {
	arm := os.Getenv("SAME_OWNER_COALESCE")
	if arm == "" {
		t.Skip("opt-in adjacent transaction experiment")
	}
	if arm != "serial" && arm != "group" && arm != "coalesce" {
		t.Fatal("invalid arm")
	}
	p := dbtest.Fixture(t)
	ctx := health.WithExperimentalPackedSlab(t.Context())
	seedDevice(t, p)
	const owners = 8
	const width = 64
	const rounds = 24
	for i := 2; i <= owners; i++ {
		mustExec(t, p, "INSERT INTO oldperson(old_id,name) VALUES(?,?)", i, fmt.Sprintf("resident-%d", i))
		mustExec(t, p, "INSERT INTO device(device_id,device_no,secret,old_id) SELECT ?,?,secret,? FROM device WHERE device_id=1", i, fmt.Sprintf("WATCH%03d", i), i)
	}
	mustExec(t, p, "ALTER TABLE health_change MODIFY payload_cipher MEDIUMBLOB NULL")
	h := testHandler(t, p)
	for i := 1; i <= owners; i++ {
		if _, err := health.Latest(ctx, p, int64(i), h.Box); err != nil {
			t.Fatal(err)
		}
	}
	var schema string
	var pageSize int
	if err := p.QueryRowContext(ctx, "SELECT DATABASE(),@@innodb_page_size").Scan(&schema, &pageSize); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 10, 23, 0, 0, 0, 0, time.UTC)
	makeUpload := func(id, version int) []health.Sample {
		samples := make([]health.Sample, width)
		for i := range samples {
			ts := at.Add(time.Duration(i) * time.Second)
			samples[i] = health.Sample{RecordID: fmt.Sprintf("sample-%d", i), Source: "watch", SourceDevice: fmt.Sprintf("WATCH%03d", id), Metric: "heart_rate", Unit: "count/min", Value: health.Number(60 + float64(version%30)), Start: ts, End: ts, Version: int64(version)}
		}
		return samples
	}
	// Return committed member cursors only. This deliberately accepts only
	// all-new versions; duplicate/mixed requests must take the regular path.
	save := func(id int, members [][]health.Sample, merge bool, beforeCommit func(*sql.Tx) error) ([]int64, time.Duration, error) {
		if len(members) < 1 || len(members) > 2 {
			return nil, 0, errors.New("member bound")
		}
		number := fmt.Sprintf("WATCH%03d", id)
		batches := make([]health.PreparedBatch, len(members))
		combined := make([]health.Sample, 0, 2*width)
		for i, samples := range members {
			if len(samples) != width {
				return nil, 0, errors.New("fixture batch size")
			}
			b, err := health.PrepareDeviceBatch(number, samples)
			if err != nil {
				return nil, 0, err
			}
			batches[i] = b
			if merge {
				combined = append(combined, samples...)
			}
		}
		if merge {
			b, err := health.PrepareDeviceBatch(number, combined)
			if err != nil {
				return nil, 0, err
			}
			batches = []health.PreparedBatch{b}
		}
		tx, err := p.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
		if err != nil {
			return nil, 0, err
		}
		defer tx.Rollback()
		d, err := scanHealthDevice(tx.QueryRowContext(ctx, "SELECT "+healthDeviceCols+" FROM device WHERE device_id=? FOR UPDATE", id))
		if err != nil {
			return nil, 0, err
		}
		if d.ID != int64(id) || d.No != number || d.OldID == nil || *d.OldID != int64(id) || d.HealthEpoch != 1 || devicecredential.Check(testSecret, d.Secret, d.Status) != devicecredential.Valid {
			return nil, 0, errors.New("binding changed")
		}
		cursors := make([]int64, 0, len(members))
		for i := range batches {
			cursor, duplicates, err := batches[i].SaveProtected(ctx, tx, health.Owner{OldID: *d.OldID, DeviceID: &d.ID, Epoch: d.HealthEpoch}, h.Box)
			if err != nil {
				return nil, 0, err
			}
			if duplicates != 0 {
				return nil, 0, errors.New("fixture only accepts all-new versions")
			}
			if merge {
				for j := range members {
					cursors = append(cursors, cursor-int64((len(members)-1-j)*width))
				}
			} else {
				cursors = append(cursors, cursor)
			}
			if err = touchHealthDevice(ctx, tx, d.ID, time.Now()); err != nil {
				return nil, 0, err
			}
		}
		if beforeCommit != nil {
			if err = beforeCommit(tx); err != nil {
				return nil, 0, err
			}
		}
		started := time.Now()
		err = tx.Commit()
		elapsed := time.Since(started)
		if err != nil {
			return nil, elapsed, err
		}
		return cursors, elapsed, nil
	}
	count := func(owner int) int64 {
		t.Helper()
		var n int64
		if err := p.QueryRowContext(ctx, "SELECT COUNT(*) FROM health_change WHERE old_id=?", owner).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	ackCursors := make([][]int64, owners+1)
	for id := 1; id <= owners; id++ {
		c, _, err := save(id, [][]health.Sample{makeUpload(id, 1)}, false, nil)
		if err != nil {
			t.Fatal(err)
		}
		ackCursors[id] = append(ackCursors[id], c...)
	}
	// A reader on a separate connection cannot see either member before commit.
	// Force a rollback after all SQL has succeeded and verify no ack/cursor leaks.
	abort := errors.New("injected rollback before durable commit")
	cursors, _, err := save(1, [][]health.Sample{makeUpload(1, 2), makeUpload(1, 3)}, true, func(tx *sql.Tx) error {
		var n int64
		if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM health_change WHERE old_id=1").Scan(&n); err != nil {
			return err
		}
		if n != 3*width || count(1) != width {
			return errors.New("precommit visibility violation")
		}
		return abort
	})
	if !errors.Is(err, abort) || len(cursors) != 0 || count(1) != width {
		t.Fatal("rollback/ack", cursors, err)
	}
	conflict := makeUpload(1, 2)
	conflict[0].Value = health.Number(99)
	if cursors, _, err = save(1, [][]health.Sample{makeUpload(1, 2), conflict}, true, nil); !errors.Is(err, health.ErrConflict) || len(cursors) != 0 || count(1) != width {
		t.Fatal("conflict/ack", cursors, err)
	}
	// Kill the actual transaction connection before COMMIT. A failed COMMIT
	// must not return member cursors; retry uses original versions.
	if cursors, _, err = save(1, [][]health.Sample{makeUpload(1, 2), makeUpload(1, 3)}, true, func(tx *sql.Tx) error {
		var id uint64
		if err := tx.QueryRowContext(ctx, "SELECT CONNECTION_ID()").Scan(&id); err != nil {
			return err
		}
		_, err := p.ExecContext(ctx, fmt.Sprintf("KILL CONNECTION %d", id))
		return err
	}); err == nil || len(cursors) != 0 || count(1) != width {
		t.Fatal("failed commit/ack", cursors, err)
	}
	mixedPhysicalDrain(t, p.DB, "before_"+arm)
	snapshotPageLayout(t, p.DB, schema, arm, "before", pageSize)
	before := readMixedDBSnapshot(t, p.DB)
	initial := mixedPhysicalGauges(t, p.DB)
	files := mixedTableFileBytes(t, p.DB)
	start := time.Now()
	stamp := start.UnixMicro()
	var acks, commits []float64
	for round := 0; round < rounds; round++ {
		for id := 1; id <= owners; id++ {
			first, second := makeUpload(id, 2+2*round), makeUpload(id, 3+2*round)
			arrived := time.Now()
			if arm == "serial" {
				for _, s := range [][]health.Sample{first, second} {
					c, commit, err := save(id, [][]health.Sample{s}, false, nil)
					if err != nil || len(c) != 1 {
						t.Fatal("serial", c, err)
					}
					ackCursors[id] = append(ackCursors[id], c...)
					commits = append(commits, float64(commit)/1e6)
					acks = append(acks, float64(time.Since(arrived))/1e6)
				}
			} else {
				c, commit, err := save(id, [][]health.Sample{first, second}, arm == "coalesce", nil)
				if err != nil || len(c) != 2 || c[1]-c[0] != width {
					t.Fatal("group", c, err)
				}
				ackCursors[id] = append(ackCursors[id], c...)
				commits = append(commits, float64(commit)/1e6)
				ack := float64(time.Since(arrived)) / 1e6
				acks = append(acks, ack, ack)
			}
		}
	}
	elapsed := time.Since(start)
	traffic := readMixedDBSnapshot(t, p.DB)
	end := mixedPhysicalGauges(t, p.DB)
	mixedPhysicalDrain(t, p.DB, "after_"+arm)
	endStamp := time.Now().UnixMicro()
	final := readMixedDBSnapshot(t, p.DB)
	drained := mixedPhysicalGauges(t, p.DB)
	tableBytes := mixedFileDelta(files, mixedTableFileBytes(t, p.DB))
	snapshotPageLayout(t, p.DB, schema, arm, "after", pageSize)
	want := int64((1 + 2*rounds) * width)
	// Authenticate every immutable event and check per-upload order, final
	// latest and no intermediate version collapse. This is outside timing.
	for id := 1; id <= owners; id++ {
		if count(id) != want {
			t.Fatal("history count", id, count(id), want)
		}
		var after int64
		var n int
		for {
			page, err := health.ListChanges(ctx, p, int64(id), after, 256, h.Box)
			if err != nil {
				t.Fatal(err)
			}
			for _, raw := range page.Items {
				var r health.Record
				if err = json.Unmarshal(raw, &r); err != nil {
					t.Fatal(err)
				}
				v := n/width + 1
				k := n % width
				if r.OldID != int64(id) || r.DeviceID == nil || *r.DeviceID != int64(id) || r.Epoch != 1 || r.Sample.Version != int64(v) || r.Sample.RecordID != fmt.Sprintf("sample-%d", k) {
					t.Fatalf("history order %d/%d: %+v", id, n, r)
				}
				if k == width-1 && r.Revision != ackCursors[id][v-1] {
					t.Fatal("ack cursor mismatch", id, v, r.Revision, ackCursors[id][v-1])
				}
				n++
			}
			after = page.NextCursor
			if !page.HasMore {
				break
			}
		}
		if int64(n) != want {
			t.Fatal("authenticated count", n, want)
		}
		latest, err := health.Latest(ctx, p, int64(id), h.Box)
		if err != nil || len(latest) != 1 || latest[0].Sample.Version != 1+2*rounds || latest[0].Sample.RecordID != "sample-63" {
			t.Fatal("latest", id, latest, err)
		}
	}
	var current int
	if err := p.QueryRowContext(ctx, "SELECT COUNT(*) FROM health_sample").Scan(&current); err != nil || current != owners*width {
		t.Fatal("current rows", current, err)
	}
	if err := health.VerifySampleReferenceIntegrity(ctx, p); err != nil {
		t.Fatal(err)
	}
	// Revalidate the device row after a binding change, not an earlier snapshot.
	mustExec(t, p, "UPDATE device SET old_id=2 WHERE device_id=1")
	if c, _, err := save(1, [][]health.Sample{makeUpload(1, 2*rounds+2), makeUpload(1, 2*rounds+3)}, true, nil); err == nil || len(c) != 0 || count(1) != want {
		t.Fatal("stale binding", c, err)
	}
	p99 := func(v []float64) float64 { slices.Sort(v); return v[(99*len(v)+99)/100-1] }
	rows := owners * rounds * 2 * width
	value := map[string]any{"arm": arm, "phase": arm, "schema": schema, "page_size": pageSize, "start_us": stamp, "end_us": endStamp, "rows": rows, "table_bytes": tableBytes, "initial": initial, "traffic_end": end, "drained": drained, "traffic": traffic.delta(before), "complete": final.delta(before), "commits": len(commits), "logical_acks": len(acks), "ack_p99_ms": p99(acks), "commit_p99_ms": p99(commits), "samples_per_s": float64(rows) / elapsed.Seconds()}
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("SAME_OWNER_COALESCE %s", raw)
	t.Logf("PAGE_OFFSET_WINDOW %s", raw)
}
