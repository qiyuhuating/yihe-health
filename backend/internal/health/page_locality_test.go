package health

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"
)

func TestPageLocalityPreservesHistoryMySQL(t *testing.T) {
	p, box, samples := protectedWriteFixture(t)
	ctx := WithExperimentalPageLocality(t.Context())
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
	a2.Value = Number(91)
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
	conflict.Value = Number(99)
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
