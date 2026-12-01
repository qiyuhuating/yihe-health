package handlers

import (
	"database/sql"
	"encoding/json"
	"os"
	"testing"
)

// The experiment holds the same narrow instrumentation set in both arms.
// Native history recording is the only variable. These global settings must
// only be changed on an exclusive disposable MySQL instance.
func configureMixedPSFileTrace(t *testing.T, db *sql.DB) {
	t.Helper()
	if os.Getenv("MIXED_PS_FILE_MODE") != "1" {
		if os.Getenv("MIXED_PS_FILE_TRACE") != "" {
			t.Fatal("trace requires MIXED_PS_FILE_MODE=1")
		}
		return
	}
	if os.Getenv("MIXED_FIXED_ARRIVALS") != "1" {
		t.Fatal("file trace requires fixed arrivals")
	}
	for _, query := range []string{
		"UPDATE performance_schema.setup_instruments SET ENABLED='NO' WHERE NAME LIKE 'wait/%' AND NAME NOT IN ('wait/io/file/innodb/innodb_log_file','wait/io/file/innodb/innodb_dblwr_file','wait/io/file/innodb/innodb_data_file','wait/io/file/sql/binlog')",
		"UPDATE performance_schema.setup_instruments SET ENABLED='YES',TIMED='YES' WHERE NAME IN ('wait/io/file/innodb/innodb_log_file','wait/io/file/innodb/innodb_dblwr_file','wait/io/file/innodb/innodb_data_file','wait/io/file/sql/binlog')",
		"UPDATE performance_schema.setup_consumers SET ENABLED='YES' WHERE NAME IN ('events_waits_current','events_statements_current')",
		"UPDATE performance_schema.setup_consumers SET ENABLED='NO' WHERE NAME IN ('events_waits_history','events_statements_history')",
	} {
		if _, err := db.ExecContext(t.Context(), query); err != nil {
			t.Fatal(err)
		}
	}
	enabled := "NO"
	if os.Getenv("MIXED_PS_FILE_TRACE") != "" {
		enabled = "YES"
	}
	if _, err := db.ExecContext(t.Context(), "UPDATE performance_schema.setup_consumers SET ENABLED=? WHERE NAME IN ('events_waits_history_long','events_statements_history_long')", enabled); err != nil {
		t.Fatal(err)
	}
}

// Opt-in diagnostics for an exclusive disposable server only. The trace
// contains event names, file operations, sizes, thread IDs and timer values,
// not SQL text or data payloads. Never poll during the measured workload.
func beginMixedPSFileTrace(t *testing.T, db *sql.DB) string {
	t.Helper()
	path := os.Getenv("MIXED_PS_FILE_TRACE")
	if path == "" {
		return ""
	}
	if os.Getenv("MIXED_FIXED_ARRIVALS") != "1" {
		t.Fatal("file trace requires fixed arrivals")
	}
	var enabled int
	if err := db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM performance_schema.setup_consumers WHERE NAME IN ('events_waits_current','events_waits_history_long','events_statements_current','events_statements_history_long') AND ENABLED='YES'`).Scan(&enabled); err != nil || enabled != 4 {
		t.Fatalf("enable wait and statement history_long/current on isolated server: enabled=%d err=%v", enabled, err)
	}
	for _, query := range []string{
		"TRUNCATE performance_schema.events_waits_history_long",
		"TRUNCATE performance_schema.events_statements_history_long",
	} {
		if _, err := db.ExecContext(t.Context(), query); err != nil {
			t.Fatal(err)
		}
	}
	var marker string
	if err := db.QueryRowContext(t.Context(), "SELECT 'yihe_ps_begin'").Scan(&marker); err != nil {
		t.Fatal(err)
	}
	return path
}

type mixedPSEvent struct {
	Kind      string `json:"kind"`
	Thread    uint64 `json:"thread"`
	Event     string `json:"event"`
	Operation string `json:"operation,omitempty"`
	Start     uint64 `json:"start_ps"`
	End       uint64 `json:"end_ps"`
	Bytes     uint64 `json:"bytes,omitempty"`
}

func endMixedPSFileTrace(t *testing.T, db *sql.DB, path string) {
	t.Helper()
	if path == "" {
		return
	}
	var marker string
	if err := db.QueryRowContext(t.Context(), "SELECT 'yihe_ps_end'").Scan(&marker); err != nil {
		t.Fatal(err)
	}
	// The native statement and wait timers are distinct. Freeze histories
	// before export and never clip the file-event stream using statement timers.
	if _, err := db.ExecContext(t.Context(), "UPDATE performance_schema.setup_consumers SET ENABLED='NO' WHERE NAME IN ('events_waits_history_long','events_statements_history_long')"); err != nil {
		t.Fatal(err)
	}
	var start, end uint64
	if err := db.QueryRowContext(t.Context(), `SELECT MAX(CASE WHEN SQL_TEXT="SELECT 'yihe_ps_begin'" THEN TIMER_END END), MAX(CASE WHEN SQL_TEXT="SELECT 'yihe_ps_end'" THEN TIMER_START END) FROM performance_schema.events_statements_history_long WHERE CURRENT_SCHEMA=DATABASE()`).Scan(&start, &end); err != nil || end <= start {
		t.Fatalf("missing trace markers: start=%d end=%d err=%v", start, end, err)
	}
	var wc, sc, wl, sl uint64
	if err := db.QueryRowContext(t.Context(), `SELECT (SELECT COUNT(*) FROM performance_schema.events_waits_history_long), (SELECT COUNT(*) FROM performance_schema.events_statements_history_long), @@performance_schema_events_waits_history_long_size, @@performance_schema_events_statements_history_long_size`).Scan(&wc, &sc, &wl, &sl); err != nil || wc >= wl || sc >= sl {
		t.Fatalf("history coverage unavailable or ring full: waits=%d/%d statements=%d/%d err=%v", wc, wl, sc, sl, err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	enc := json.NewEncoder(f)
	capture := func(kind, query string, args ...any) {
		rows, err := db.QueryContext(t.Context(), query, args...)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			v := mixedPSEvent{Kind: kind}
			if err := rows.Scan(&v.Thread, &v.Event, &v.Operation, &v.Start, &v.End, &v.Bytes); err != nil {
				t.Fatal(err)
			}
			if err := enc.Encode(v); err != nil {
				t.Fatal(err)
			}
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
	}
	capture("commit", `SELECT THREAD_ID,EVENT_NAME,'',TIMER_START,TIMER_END,0 FROM performance_schema.events_statements_history_long WHERE CURRENT_SCHEMA=DATABASE() AND EVENT_NAME='statement/sql/commit' AND TIMER_START<? AND TIMER_END>?`, end, start)
	// Export only statement labels, never SQL text or sample payload.
	capture("current_upsert", `SELECT THREAD_ID,EVENT_NAME,'',TIMER_START,TIMER_END,0 FROM performance_schema.events_statements_history_long WHERE CURRENT_SCHEMA=DATABASE() AND EVENT_NAME='statement/sql/insert' AND SQL_TEXT LIKE 'INSERT INTO health_sample(%' AND TIMER_START<? AND TIMER_END>?`, end, start)
	capture("history_insert", `SELECT THREAD_ID,EVENT_NAME,'',TIMER_START,TIMER_END,0 FROM performance_schema.events_statements_history_long WHERE CURRENT_SCHEMA=DATABASE() AND EVENT_NAME='statement/sql/insert' AND SQL_TEXT LIKE 'INSERT INTO health_change(%' AND TIMER_START<? AND TIMER_END>?`, end, start)
	capture("file", `SELECT THREAD_ID,EVENT_NAME,OPERATION,TIMER_START,TIMER_END,COALESCE(NUMBER_OF_BYTES,0) FROM performance_schema.events_waits_history_long WHERE EVENT_NAME IN ('wait/io/file/innodb/innodb_log_file','wait/io/file/innodb/innodb_dblwr_file','wait/io/file/innodb/innodb_data_file','wait/io/file/sql/binlog') AND OPERATION IN ('sync','write') AND TIMER_START IS NOT NULL AND TIMER_END IS NOT NULL`)
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	t.Logf("MIXED_PS_TRACE wait_history=%d/%d statement_history=%d/%d start_ps=%d end_ps=%d", wc, wl, sc, sl, start, end)
}
