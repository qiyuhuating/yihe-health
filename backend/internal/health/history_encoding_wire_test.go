package health

import (
	"database/sql"
	"testing"
)

// Measure actual MySQL session bytes received for the same history INSERT.
// Roll back each arm so revisions, row counts and all bound values except
// ciphertext are identical. This is a transport test, not a durability test.
func TestHistoryEncodingWireBytesMySQL(t *testing.T) {
	p, box, samples := protectedWriteFixture(t)
	ctx := t.Context()
	if _, err := p.ExecContext(ctx, "ALTER TABLE health_change MODIFY payload_cipher MEDIUMBLOB NULL"); err != nil {
		t.Fatal(err)
	}
	batch, err := PrepareBatch(samples[:64])
	if err != nil {
		t.Fatal(err)
	}
	owner := Owner{OldID: 1, Epoch: 1}
	batch.PrepareOwner(owner)
	events := make([]uint8, 64)
	for i := range events {
		events[i] = uint8(i)
		batch.input[i].revision = int64(i + 1)
	}
	conn, err := p.DB.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	sizes := make(map[string]uint64)
	for _, mode := range []struct {
		name     string
		encoding historyEncoding
	}{{"text", historyText}, {"binary", historyBinary}, {"packed", historyPacked}} {
		t.Run(mode.name, func(t *testing.T) {
			tx, err := conn.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			read := func() uint64 {
				t.Helper()
				var name string
				var n uint64
				if err := tx.QueryRowContext(ctx, "SHOW SESSION STATUS LIKE 'Bytes_received'").Scan(&name, &n); err != nil {
					t.Fatal(err)
				}
				return n
			}
			args, buf, err := appendChangeRows(make([]any, 0, 320), owner, batch.input, events, box, mode.encoding)
			if err != nil {
				t.Fatal(err)
			}
			defer releaseHistoryBuffer(buf)
			before := read()
			result, err := tx.ExecContext(ctx, batchSQL(batchChanges, 64), args...)
			if err != nil {
				t.Fatal(err)
			}
			after := read()
			if n, err := result.RowsAffected(); err != nil || n != 64 || after <= before {
				t.Fatal("wire accounting", n, err)
			}
			sizes[mode.name] = after - before
			t.Logf("HISTORY_WIRE arm=%s received_bytes=%d rows=64", mode.name, after-before)
		})
	}
	if !(sizes["packed"] < sizes["binary"] && sizes["binary"] < sizes["text"]) {
		t.Fatalf("wire reduction missing: %v", sizes)
	}
}
