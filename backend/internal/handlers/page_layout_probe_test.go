package handlers

import (
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"
)

// Snapshot only page headers in an exclusive, drained local fixture. The
// 16 KiB uncompressed InnoDB FIL/PAGE header has page type at 24, level at
// 64, index ID at 66. Endpoints cannot identify transient reuse between them.
func snapshotPageLayout(t *testing.T, db *sql.DB, schema, phase, endpoint string, pageSize int) {
	t.Helper()
	if os.Getenv("COALESCE_PAGE_HEADERS") != "1" {
		return
	}
	if pageSize != 16384 {
		t.Fatal("expected default 16 KiB pages")
	}
	var dataDir string
	if err := db.QueryRowContext(t.Context(), "SELECT @@datadir").Scan(&dataDir); err != nil {
		t.Fatal(err)
	}
	type header struct {
		Type  uint16 `json:"type"`
		Index uint64 `json:"index,omitempty"`
		Level uint16 `json:"level,omitempty"`
	}
	type tableLayout struct {
		Bytes   int64             `json:"bytes"`
		Indexes map[uint64]string `json:"indexes"`
		Pages   map[int]header    `json:"pages"`
	}
	layouts := map[string]tableLayout{}
	for _, table := range []string{"health_sample", "health_change"} {
		indexes := map[uint64]string{}
		rows, err := db.QueryContext(t.Context(), "SELECT i.INDEX_ID,i.NAME FROM information_schema.INNODB_INDEXES i JOIN information_schema.INNODB_TABLES t ON i.TABLE_ID=t.TABLE_ID WHERE t.NAME=?", schema+"/"+table)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var id uint64
			var name string
			if err := rows.Scan(&id, &name); err != nil {
				rows.Close()
				t.Fatal(err)
			}
			indexes[id] = name
		}
		if err = rows.Err(); err != nil {
			rows.Close()
			t.Fatal(err)
		}
		rows.Close()
		if len(indexes) == 0 {
			t.Fatal("no InnoDB indexes", table)
		}
		f, err := os.Open(filepath.Join(dataDir, schema, table+".ibd"))
		if err != nil {
			t.Fatal(err)
		}
		info, err := f.Stat()
		if err != nil {
			f.Close()
			t.Fatal(err)
		}
		if info.Size()%int64(pageSize) != 0 || info.Size() > 512<<20 {
			f.Close()
			t.Fatal("invalid fixture file size", info.Size())
		}
		layout := tableLayout{Bytes: info.Size(), Indexes: indexes, Pages: map[int]header{}}
		var b [74]byte
		for off := int64(0); off < info.Size(); off += int64(pageSize) {
			if _, err = f.ReadAt(b[:], off); err != nil {
				f.Close()
				if err == io.EOF {
					t.Fatal("short page header")
				}
				t.Fatal(err)
			}
			typ := binary.BigEndian.Uint16(b[24:26])
			if typ == 0 {
				continue
			}
			page := int(off / int64(pageSize))
			if binary.BigEndian.Uint32(b[4:8]) != uint32(page) {
				continue
			}
			h := header{Type: typ}
			if typ == 17855 {
				h.Level = binary.BigEndian.Uint16(b[64:66])
				h.Index = binary.BigEndian.Uint64(b[66:74])
				if _, ok := indexes[h.Index]; !ok {
					continue
				}
			}
			layout.Pages[page] = h
		}
		f.Close()
		if len(layout.Pages) == 0 {
			t.Fatal("no classified page headers", table)
		}
		layouts[table+".ibd"] = layout
	}
	raw, err := json.Marshal(map[string]any{"schema": schema, "phase": phase, "endpoint": endpoint, "tables": layouts})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("PAGE_LAYOUT %s", raw)
}
