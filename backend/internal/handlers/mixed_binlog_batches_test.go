package handlers

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// Export event metadata only, never SQL text or row images. The position
// range is exactly the fixed traffic interval, not the setup or drain.
func exportBinlogBoundaries(t *testing.T, db *sql.DB, dir string, before, after binlogPosition) {
	t.Helper()
	if dir != os.Getenv("MIXED_ENGINE_TRACE") || os.Getenv("MIXED_ENGINE_DETAIL") != "1" || before.file != after.file || after.pos <= before.pos {
		t.Fatal("binlog batch requires isolated detailed trace")
	}
	rows, err := db.QueryContext(t.Context(), "SHOW BINLOG EVENTS IN ? FROM ?", before.file, before.pos)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var xids []uint64
	var ranges [][2]uint64
	var gtidStart uint64
	var payloadEnd uint64
	var compressed uint64
	last := before.pos
	for rows.Next() {
		var file, kind, info string
		var pos, server, end uint64
		if err = rows.Scan(&file, &pos, &kind, &server, &end, &info); err != nil {
			t.Fatal(err)
		}
		if end > after.pos {
			break
		}
		// SHOW BINLOG EVENTS expands a compressed payload into logical
		// events sharing the physical end offset. Count its inner Xid once.
		if file == before.file && pos == last && end == last && payloadEnd == last {
			if kind == "Xid" {
				if gtidStart == 0 {
					t.Fatal("compressed Xid without GTID")
				}
				xids = append(xids, last)
				ranges = append(ranges, [2]uint64{gtidStart, last})
				compressed++
				gtidStart, payloadEnd = 0, 0
			}
			continue
		}
		if payloadEnd != 0 {
			t.Fatal("compressed payload missing inner Xid")
		}
		if file != before.file || pos != last || end <= pos {
			t.Fatal("binlog discontinuity")
		}
		last = end
		switch kind {
		case "Gtid", "Anonymous_Gtid":
			gtidStart = pos
		case "Transaction_payload":
			if gtidStart == 0 {
				t.Fatal("compressed payload without GTID")
			}
			payloadEnd = end
		case "Xid":
			if gtidStart == 0 {
				t.Fatal("missing GTID boundary")
			}
			xids = append(xids, end)
			ranges = append(ranges, [2]uint64{gtidStart, end})
			gtidStart = 0
		}
	}
	if err = rows.Err(); err != nil {
		t.Fatal(err)
	}
	if last != after.pos || len(xids) == 0 || payloadEnd != 0 {
		t.Fatal("incomplete binlog interval")
	}
	raw, err := json.Marshal(map[string]any{"file": before.file, "start": before.pos, "end": after.pos, "xids": xids, "ranges": ranges, "compressed_xids": compressed})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "binlog-boundaries.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	t.Logf("MIXED_BINLOG_BOUNDARIES xid=%d start=%d end=%d compressed=%d", len(xids), before.pos, after.pos, compressed)
}
