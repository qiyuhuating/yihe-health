package health

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"yihe-care/internal/db/dbtest"
	"yihe-care/internal/securestore"
)

func TestIndexedBatchPersistsAllVersionsAndTombstones(t *testing.T) {
	pool := dbtest.MySQL(t)
	ctx := context.Background()
	if _, err := pool.ExecContext(ctx, "INSERT INTO oldperson(old_id,name) VALUES(1,'layout')"); err != nil {
		t.Fatal(err)
	}
	_, base := sampleBenchmarkInput()
	samples := make([]Sample, 200)
	for i := range samples {
		s := base
		s.RecordID = fmt.Sprint(i % 50)
		s.Version = int64(i/50 + 1)
		s.Value = new(float64(60 + s.Version))
		if s.Version == 4 && i%7 == 0 {
			s.Deleted = true
			s.Value = nil
		}
		samples[i] = s
	}
	save := func(wantDuplicates int) {
		tx, err := pool.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		rev, duplicates, err := SaveBatch(ctx, tx, Owner{OldID: 1}, samples)
		if err != nil || rev != 200 || duplicates != wantDuplicates {
			t.Fatalf("rev=%d duplicates=%d err=%v", rev, duplicates, err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	save(0)
	save(200)
	rows, err := pool.QueryContext(ctx, "SELECT revision,payload FROM health_change ORDER BY revision")
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for rows.Next() {
		var revision int64
		var payload []byte
		var record Record
		if err := rows.Scan(&revision, &payload); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(payload, &record); err != nil {
			t.Fatal(err)
		}
		want := samples[count]
		if revision != int64(count+1) || record.Revision != revision || record.Sample.RecordID != want.RecordID || record.Sample.Version != want.Version || record.Sample.Deleted != want.Deleted {
			t.Fatalf("history %d differs: %+v", count, record)
		}
		count++
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	rows.Close()
	if count != 200 {
		t.Fatalf("history collapsed to %d", count)
	}
	rows, err = pool.QueryContext(ctx, "SELECT revision,payload FROM health_sample ORDER BY revision")
	if err != nil {
		t.Fatal(err)
	}
	count = 0
	for rows.Next() {
		var revision int64
		var payload []byte
		var sample Sample
		if err := rows.Scan(&revision, &payload); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(payload, &sample); err != nil {
			t.Fatal(err)
		}
		if sample.Version != 4 || revision != int64(151+count) || sample.Deleted != samples[150+count].Deleted {
			t.Fatalf("final version differs: %d %+v", revision, sample)
		}
		count++
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	rows.Close()
	if count != 50 {
		t.Fatalf("final count %d", count)
	}
}

func TestConditionalPreviousPayloadPreservesMixedVersionsAndConflicts(t *testing.T) {
	pool := dbtest.MySQL(t)
	ctx := context.Background()
	if _, err := pool.ExecContext(ctx, "INSERT INTO oldperson(old_id,name) VALUES(1,'pruned')"); err != nil {
		t.Fatal(err)
	}
	_, a := sampleBenchmarkInput()
	a.RecordID = "a"
	a.Version = 4
	a.Metadata = map[string]string{"large": strings.Repeat("x", 1024)}
	b := a
	b.RecordID = "b"
	b.Version = 12
	owner := Owner{OldID: 1}
	save := func(samples []Sample) (int64, int, error) {
		tx, err := pool.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		rev, duplicates, err := SaveBatch(ctx, tx, owner, samples)
		if err == nil {
			err = tx.Commit()
		}
		return rev, duplicates, err
	}
	if _, d, err := save([]Sample{a, b}); err != nil || d != 0 {
		t.Fatal(d, err)
	}
	aKey, bKey := identityHash(owner, a), identityHash(owner, b)
	rows, err := pool.QueryContext(ctx, batchSQL(batchLookup, 2), int64(10), aKey[:], bKey[:])
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for rows.Next() {
		var id string
		var prior storedSample
		var ciphertext *string
		if err := rows.Scan(&id, &prior.version, &prior.revision, &prior.payload, &ciphertext); err != nil {
			t.Fatal(err)
		}
		if ciphertext != nil {
			t.Fatal("legacy writer unexpectedly added ciphertext")
		}
		if prior.version == 4 && prior.payload != nil {
			t.Fatal("obsolete JSON was transferred")
		}
		if prior.version == 12 && !bytes.Contains(prior.payload, []byte("large")) {
			t.Fatal("needed conflict payload was omitted")
		}
		seen++
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	rows.Close()
	if seen != 2 {
		t.Fatal(seen)
	}
	a.Version = 5
	if rev, d, err := save([]Sample{a, b}); err != nil || d != 1 || rev != 3 {
		t.Fatal("mixed update/replay changed", rev, d, err)
	}
	a.Version = 6
	b.Value = new(float64(199))
	if _, _, err := save([]Sample{a, b}); !errors.Is(err, ErrConflict) {
		t.Fatal("equal-version conflict lost", err)
	}
	var count, version int64
	if err := pool.QueryRowContext(ctx, "SELECT count(*) FROM health_change").Scan(&count); err != nil || count != 3 {
		t.Fatal("failed batch persisted history", count, err)
	}
	if err := pool.QueryRowContext(ctx, "SELECT version FROM health_sample WHERE sample_id=UNHEX(?)", identityDigest(owner, a)).Scan(&version); err != nil || version != 5 {
		t.Fatal("failed batch persisted current row", version, err)
	}
}

func TestBatchUnicodeCorrectionsMySQL(t *testing.T) {
	for _, encrypted := range []bool{false, true} {
		name := "plaintext"
		if encrypted {
			name = "protected"
		}
		t.Run(name, func(t *testing.T) {
			p, box, samples := protectedWriteFixture(t)
			if !encrypted {
				box = (*securestore.Box)(nil)
			}
			ctx := t.Context()
			a, b, c := samples[0], samples[1], samples[2]
			a.SourceDevice = "\u8bbe\u5907-A'\u03b2"
			b.SourceDevice = a.SourceDevice
			c.SourceDevice = a.SourceDevice
			a2, b2 := a, b
			a2.Version = 2
			a2.Value = new(float64(91))
			a2.Start = a.Start.Add(10 * time.Second)
			a2.End = a2.Start
			b2.Version = 2
			b2.Deleted = true
			b2.Value = nil
			a3 := a2
			a3.Version = 3
			a3.Value = new(float64(92))
			save := func(input []Sample, want int) {
				t.Helper()
				d, err := saveProtectedFixture(ctx, p, box, input)
				if err != nil || d != want {
					t.Fatal("save", d, err)
				}
			}
			save([]Sample{a, b}, 0)
			save([]Sample{a2, b2, a3}, 0)

			save([]Sample{a2, b2, a3}, 3)
			conflict := a3
			conflict.Value = new(float64(99))
			if _, err := saveProtectedFixture(ctx, p, box, []Sample{conflict, c}); !errors.Is(err, ErrConflict) {
				t.Fatal("conflict", err)
			}
			b3 := b
			b3.Version = 3
			b3.Value = new(float64(73))
			save([]Sample{b3, c}, 0)

			got, err := ListChanges(ctx, p, 1, 0, 20, box)
			if err != nil || len(got.Items) != 7 {
				t.Fatal("history", len(got.Items), err)
			}
			want := []Sample{a, b, a2, b2, a3, b3, c}
			for i, raw := range got.Items {
				var r Record
				if err = json.Unmarshal(raw, &r); err != nil {
					t.Fatal(err)
				}
				if r.Revision != int64(i+1) || r.Sample.RecordID != want[i].RecordID || r.Sample.Version != want[i].Version || r.Sample.SourceDevice != want[i].SourceDevice || r.Sample.Deleted != want[i].Deleted || !r.Sample.Start.Equal(want[i].Start) {
					t.Fatal("history event", i, r)
				}
			}
			latest, err := Latest(ctx, p, 1, box)
			if err != nil || len(latest) != 1 || latest[0].Sample.RecordID != a.RecordID || latest[0].Sample.Version != 3 {
				t.Fatal("latest", latest, err)
			}
			var count int
			if err = p.QueryRowContext(ctx, "SELECT COUNT(*) FROM health_sample").Scan(&count); err != nil || count != 3 {
				t.Fatal("current", count, err)
			}
			if encrypted {
				if err = VerifySampleReferenceIntegrity(ctx, p); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestPackedBatchPreservesHistoryMySQL(t *testing.T) {
	p, box, samples := protectedWriteFixture(t)
	ctx := t.Context()
	if _, err := p.ExecContext(ctx, "ALTER TABLE health_change MODIFY payload_cipher MEDIUMBLOB NULL"); err != nil {
		t.Fatal(err)
	}
	ctx = WithExperimentalPackedSlab(ctx)
	if _, err := Latest(ctx, p, 1, box); err != nil {
		t.Fatal(err)
	}
	a, b, c := samples[0], samples[1], samples[2]
	a2 := a
	a2.Version = 2
	a2.Value = new(float64(91))
	c2 := c
	c2.Version = 2
	c2.Deleted = true
	c2.Value = nil
	input := []Sample{a, b, c, a2, c2, a}
	if d, err := saveProtectedFixture(ctx, p, box, input); err != nil || d != 1 {
		t.Fatal("initial batch", d, err)
	}
	page, err := ListChanges(ctx, p, 1, 0, 20, box)
	if err != nil || len(page.Items) != 5 {
		t.Fatal("history", len(page.Items), err)
	}
	for i, raw := range page.Items {
		var r Record
		if err := json.Unmarshal(raw, &r); err != nil {
			t.Fatal(err)
		}
		want := input[i]
		if r.Revision != int64(i+1) || r.Sample.RecordID != want.RecordID || r.Sample.Version != want.Version || r.Sample.Deleted != want.Deleted {
			t.Fatal("history order", i, r)
		}
	}
	if d, err := saveProtectedFixture(ctx, p, box, input); err != nil || d != len(input) {
		t.Fatal("replay", d, err)
	}
	latest, err := Latest(ctx, p, 1, box)
	if err != nil || len(latest) != 1 || latest[0].Sample.RecordID != b.RecordID {
		t.Fatal("tombstone fallback", latest, err)
	}
	conflict := a2
	conflict.Value = new(float64(99))
	if _, err := saveProtectedFixture(ctx, p, box, []Sample{samples[3], conflict}); !errors.Is(err, ErrConflict) {
		t.Fatal("conflict", err)
	}
	after, err := ListChanges(ctx, p, 1, 0, 20, box)
	if err != nil || len(after.Items) != len(page.Items) {
		t.Fatal("rollback", err)
	}
	for i := range page.Items {
		if !bytes.Equal(page.Items[i], after.Items[i]) {
			t.Fatal("rollback history changed")
		}
	}
}
