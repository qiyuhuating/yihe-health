package health

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"yihe-care/internal/observability"
)

func TestHistoryTextSlabSameFixtureAB(t *testing.T) {
	if os.Getenv("RUN_HISTORY_TEXT_SLAB_AB") != "1" {
		t.Skip("opt-in: isolated MySQL comparison")
	}
	for _, mode := range []string{"fresh", "revision"} {
		t.Run(mode, func(t *testing.T) {
			p, box, samples := protectedWriteFixture(t)
			ctx := t.Context()
			var datadir string
			var redo, sync, order, compression int
			if err := p.QueryRowContext(ctx, "SELECT @@datadir,@@innodb_flush_log_at_trx_commit,@@sync_binlog,@@binlog_order_commits,@@binlog_transaction_compression").Scan(&datadir, &redo, &sync, &order, &compression); err != nil || datadir != os.Getenv("MIXED_STORAGE_ROOT")+"/data/" || redo != 1 || sync != 1 || order != 1 || compression != 0 {
				t.Fatal("requires isolated durable server", err)
			}
			if d, err := saveProtectedFixture(ctx, p, box, samples); err != nil || d != 0 {
				t.Fatal(d, err)
			}
			gen := 1
			at := samples[0].Start
			const rounds = 16
			for _, arm := range []string{"A1", "B1", "B2", "A2", "B3", "A3", "A4", "B4"} {
				encoding := historyText
				if arm[0] == 'A' {
					encoding = historyTextRows
				}
				var total, encode, insert time.Duration
				run := context.WithValue(ctx, compactHistoryKey{}, encoding)
				run = observability.WithTransactionTrace(run, func(stage string, d time.Duration) {
					switch stage {
					case "health_history_encode":
						encode += d
					case "health_history_insert":
						insert += d
					}
				})
				for range rounds {
					gen++
					for i := range samples {
						if mode == "fresh" {
							samples[i].RecordID = fmt.Sprintf("%d:%d", gen, i)
							ts := at.Add(time.Duration(gen*len(samples)+i) * time.Second)
							samples[i].Start, samples[i].End = ts, ts
						} else {
							samples[i].Version = int64(gen)
						}
					}
					started := time.Now()
					if d, err := saveProtectedFixture(run, p, box, samples); err != nil || d != 0 {
						t.Fatal(d, err)
					}
					total += time.Since(started)
				}
				t.Logf("TEXT_SLAB_AB mode=%s arm=%s rounds=%d total_ms=%.6f encode_ms=%.6f insert_ms=%.6f", mode, arm, rounds, float64(total)/float64(rounds)/1e6, float64(encode)/float64(rounds)/1e6, float64(insert)/float64(rounds)/1e6)
			}
			// Authenticate every persisted event after the shared slab has been
			// released and reused across 128 batches, not just the last batch.
			rows, err := p.QueryContext(ctx, "SELECT LOWER(HEX(sample_id)),revision,payload,payload_cipher FROM health_change WHERE old_id=1 ORDER BY revision")
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			count := 0
			for rows.Next() {
				var id string
				var rev int64
				var stored ProjectionPayload
				if err = rows.Scan(&id, &rev, &stored.JSON, &stored.Cipher); err != nil {
					t.Fatal(err)
				}
				if stored.Cipher == nil || stored.JSON != nil {
					t.Fatal("protected storage contract")
				}
				raw, err := stored.Open(box, changePayloadScope(rev, 1, id))
				if err != nil {
					t.Fatal("persistent envelope", err)
				}
				if _, err = checkedHistorySample(raw, id, 1, rev); err != nil {
					t.Fatal(err)
				}
				count++
			}
			if err = rows.Err(); err != nil || count != gen*len(samples) {
				t.Fatal("history count", count, err)
			}
			rows.Close()
			var current int
			want := len(samples)
			if mode == "fresh" {
				want *= gen
			}
			if err = p.QueryRowContext(ctx, "SELECT COUNT(*) FROM health_sample WHERE old_id=1 AND payload_cipher=0x01 AND payload IS NULL").Scan(&current); err != nil || current != want {
				t.Fatal("current references", current, want, err)
			}
			t.Logf("TEXT_SLAB_VERIFIED mode=%s history=%d current=%d", mode, count, current)
		})
	}
}
