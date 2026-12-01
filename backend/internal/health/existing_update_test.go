package health

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"yihe-care/internal/observability"
	"yihe-care/internal/securestore"
)

func TestExistingSampleUpdateMySQL(t *testing.T) {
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
			upserts, updates := 0, 0
			ctx := WithExperimentalExistingUpdate(observability.WithTransactionTrace(t.Context(), func(stage string, _ time.Duration) {
				if stage == "health_current_upsert" {
					upserts++
				}
				if stage == "health_current_update" {
					updates++
				}
			}))
			a, b, c := samples[0], samples[1], samples[2]
			a.SourceDevice = "\u8bbe\u5907-A'\u03b2"
			b.SourceDevice = a.SourceDevice
			c.SourceDevice = a.SourceDevice
			a2, b2 := a, b
			a2.Version = 2
			a2.Value = Number(91)
			a2.Start = a.Start.Add(10 * time.Second)
			a2.End = a2.Start
			b2.Version = 2
			b2.Deleted = true
			b2.Value = nil
			a3 := a2
			a3.Version = 3
			a3.Value = Number(92)
			save := func(input []Sample, want int) {
				t.Helper()
				d, err := saveProtectedFixture(ctx, p, box, input)
				if err != nil || d != want {
					t.Fatal("save", d, err)
				}
			}
			save([]Sample{a, b}, 0)
			save([]Sample{a2, b2, a3}, 0)
			if upserts != 1 || updates != 1 {
				t.Fatal("expected existing branch", upserts, updates)
			}
			save([]Sample{a2, b2, a3}, 3)
			conflict := a3
			conflict.Value = Number(99)
			if _, err := saveProtectedFixture(ctx, p, box, []Sample{conflict, c}); !errors.Is(err, ErrConflict) {
				t.Fatal("conflict", err)
			}
			b3 := b
			b3.Version = 3
			b3.Value = Number(73)
			save([]Sample{b3, c}, 0)
			if upserts != 2 || updates != 1 {
				t.Fatal("mixed batch must upsert", upserts, updates)
			}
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
