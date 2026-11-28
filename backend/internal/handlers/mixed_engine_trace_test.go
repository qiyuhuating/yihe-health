package handlers

import (
	"bufio"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

type engineThread struct {
	ID         uint64 `json:"thread"`
	TID        int    `json:"tid"`
	Name       string `json:"name"`
	StartTicks string `json:"start_ticks"`
	RunNS      uint64 `json:"run_ns"`
	RunnableNS uint64 `json:"runnable_ns"`
	Slices     uint64 `json:"slices"`
}
type engineTrace struct {
	dir                             string
	pid                             int
	before                          []engineThread
	detailed                        bool
	waitResetBefore, waitResetAfter int64
}

func engineQuery(t *testing.T, db *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), query, args...); err != nil {
		t.Fatal(err)
	}
}
func engineExport(t *testing.T, db *sql.DB, path, query string, args ...any) {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), query, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	out := bufio.NewWriterSize(f, 128*1024)
	cols, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	data := make([]sql.RawBytes, len(cols))
	dest := make([]any, len(cols))
	for i := range data {
		dest[i] = &data[i]
	}
	for rows.Next() {
		if err = rows.Scan(dest...); err != nil {
			t.Fatal(err)
		}
		for i, v := range data {
			if i > 0 {
				if _, err = out.WriteString("\t"); err != nil {
					t.Fatal(err)
				}
			}
			if strings.ContainsAny(string(v), "\t\r\n") {
				t.Fatal("non-scalar trace field")
			}
			if _, err = out.Write(v); err != nil {
				t.Fatal(err)
			}
		}
		if _, err = out.WriteString("\n"); err != nil {
			t.Fatal(err)
		}
	}
	if err = rows.Err(); err != nil {
		t.Fatal(err)
	}
	if err = out.Flush(); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
}
func engineThreads(t *testing.T, db *sql.DB, pid int) []engineThread {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), "SELECT THREAD_ID,THREAD_OS_ID,NAME FROM performance_schema.threads WHERE THREAD_OS_ID IS NOT NULL")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var result []engineThread
	for rows.Next() {
		var v engineThread
		if err = rows.Scan(&v.ID, &v.TID, &v.Name); err != nil {
			t.Fatal(err)
		}
		root := fmt.Sprintf("/proc/%d/task/%d", pid, v.TID)
		a, err := os.ReadFile(root + "/stat")
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		i := strings.LastIndexByte(string(a), ')')
		if i < 0 {
			t.Fatal("invalid proc stat")
		}
		fields := strings.Fields(string(a[i+1:]))
		if len(fields) <= 19 {
			t.Fatal("short proc stat")
		}
		v.StartTicks = fields[19]
		raw, err := os.ReadFile(root + "/schedstat")
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if _, err = fmt.Sscan(string(raw), &v.RunNS, &v.RunnableNS, &v.Slices); err != nil {
			t.Fatal(err)
		}
		result = append(result, v)
	}
	if err = rows.Err(); err != nil {
		t.Fatal(err)
	}
	return result
}
func beginMixedEngineTrace(t *testing.T, db *sql.DB) *engineTrace {
	t.Helper()
	dir := os.Getenv("MIXED_ENGINE_TRACE")
	if dir == "" {
		return nil
	}
	if !filepath.IsAbs(dir) || os.Getenv("MIXED_PS_FILE_MODE") != "1" || os.Getenv("MIXED_PS_FILE_TRACE") != "" || os.Getenv("MIXED_PHYSICAL_WRITE") == "1" || os.Getenv("MIXED_GROUP_BURSTS") != "1" {
		t.Fatal("engine trace requires isolated original fixed burst fixture, no physical/file trace")
	}
	var pidPath, datadir string
	if err := db.QueryRowContext(t.Context(), "SELECT @@pid_file,@@datadir").Scan(&pidPath, &datadir); err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(pidPath) != filepath.Dir(dir) || filepath.Dir(filepath.Clean(datadir)) != filepath.Dir(dir) {
		t.Fatal("trace path must be inside isolated server root")
	}
	raw, err := os.ReadFile(pidPath)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || pid <= 0 {
		t.Fatal("invalid mysql PID")
	}
	cmd, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	if err != nil || !strings.Contains(string(cmd), "--datadir="+filepath.Clean(datadir)) {
		t.Fatal("not the isolated server process")
	}
	if err = os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	detailed := os.Getenv("MIXED_ENGINE_DETAIL") == "1"
	engineQuery(t, db, "UPDATE performance_schema.setup_instruments SET ENABLED='NO' WHERE NAME LIKE 'wait/%'")
	condition := "NAME LIKE 'wait/synch/%/innodb/%' OR NAME LIKE 'wait/synch/%/sql/MYSQL_BIN_LOG::%' OR NAME LIKE 'wait/synch/%/sql/Commit_order_manager::%'"
	if detailed {
		condition = "NAME IN ('wait/synch/sxlock/innodb/fil_space_latch','wait/synch/mutex/innodb/log_writer_mutex','wait/synch/mutex/innodb/log_flusher_mutex','wait/synch/mutex/innodb/log_sn_mutex','wait/synch/mutex/innodb/log_files_mutex','wait/synch/mutex/innodb/flush_list_mutex','wait/synch/mutex/innodb/buf_pool_free_list_mutex','wait/synch/mutex/innodb/buf_pool_LRU_list_mutex','wait/synch/mutex/innodb/lock_wait_mutex','wait/synch/cond/innodb/commit_cond') OR NAME LIKE 'wait/synch/cond/sql/MYSQL_BIN_LOG::%' OR NAME LIKE 'wait/synch/mutex/sql/MYSQL_BIN_LOG::%'"
	}
	engineQuery(t, db, "UPDATE performance_schema.setup_instruments SET ENABLED='YES',TIMED='YES' WHERE "+condition+" OR NAME IN ('wait/io/file/innodb/innodb_log_file','wait/io/file/innodb/innodb_dblwr_file','wait/io/file/innodb/innodb_data_file','wait/io/file/sql/binlog','wait/io/file/sql/binlog_cache')")
	engineQuery(t, db, "UPDATE performance_schema.setup_consumers SET ENABLED='YES' WHERE NAME IN ('events_statements_current','events_statements_history_long','events_statements_cpu','events_waits_current')")
	enabled := "NO"
	if detailed {
		enabled = "YES"
	}
	engineQuery(t, db, "UPDATE performance_schema.setup_consumers SET ENABLED=? WHERE NAME='events_waits_history_long'", enabled)
	engineExport(t, db, filepath.Join(dir, "instruments.tsv"), "SELECT NAME FROM performance_schema.setup_instruments WHERE ENABLED='YES' AND TIMED='YES' AND NAME LIKE 'wait/%' ORDER BY NAME")
	// Establish the existing default idle pool before the snapshot. This is
	// a diagnostic warm-up, not a change of production pool limits.
	conns := make([]*sql.Conn, 0, min(16, db.Stats().MaxOpenConnections))
	for range cap(conns) {
		c, err := db.Conn(t.Context())
		if err != nil {
			for _, held := range conns {
				held.Close()
			}
			t.Fatal(err)
		}
		conns = append(conns, c)
	}
	for _, c := range conns {
		if err := c.Close(); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("MIXED_ENGINE_WARM idle=%d", db.Stats().Idle)
	engineQuery(t, db, "TRUNCATE performance_schema.events_waits_summary_by_thread_by_event_name")
	engineQuery(t, db, "TRUNCATE performance_schema.events_waits_summary_global_by_event_name")
	engineQuery(t, db, "TRUNCATE performance_schema.events_statements_history_long")
	x := &engineTrace{dir: dir, pid: pid, detailed: detailed}
	if detailed {
		x.waitResetBefore = time.Now().UnixNano()
		engineQuery(t, db, "TRUNCATE performance_schema.events_waits_history_long")
		x.waitResetAfter = time.Now().UnixNano()
	}
	x.before = engineThreads(t, db, pid)
	var marker string
	if err = db.QueryRowContext(t.Context(), "SELECT 'yihe_engine_begin'").Scan(&marker); err != nil {
		t.Fatal(err)
	}
	return x
}
func logMixedTablespaceSizes(t *testing.T, db *sql.DB, phase, arm string) {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), `SELECT SUBSTRING_INDEX(NAME,'/',-1),FILE_SIZE,ALLOCATED_SIZE,AUTOEXTEND_SIZE FROM information_schema.INNODB_TABLESPACES WHERE NAME IN (CONCAT(DATABASE(),'/health_sample'),CONCAT(DATABASE(),'/health_change')) ORDER BY NAME`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var name string
		var size, allocated, extend uint64
		if err = rows.Scan(&name, &size, &allocated, &extend); err != nil {
			t.Fatal(err)
		}
		if arm == "large" && ((name == "health_sample" && extend != 8<<20) || (name == "health_change" && extend != 16<<20)) {
			t.Fatal("wrong extent configuration")
		}
		if arm == "default" && extend != 0 {
			t.Fatal("unexpected default extent configuration")
		}
		n++
		t.Logf("MIXED_EXTENT arm=%s phase=%s table=%s size=%d allocated=%d extend=%d", arm, phase, name, size, allocated, extend)
	}
	if err = rows.Err(); err != nil || n != 2 {
		t.Fatalf("missing tablespace sizes: n=%d err=%v", n, err)
	}
}
func (x *engineTrace) end(t *testing.T, db *sql.DB) {
	t.Helper()
	if x == nil {
		return
	}
	var marker string
	if err := db.QueryRowContext(t.Context(), "SELECT 'yihe_engine_end'").Scan(&marker); err != nil {
		t.Fatal(err)
	}
	after := engineThreads(t, db, x.pid)
	// Freeze both histories before exporting. Wait and statement timers use
	// different clocks; only statement history is clipped by its own markers.
	freezeBefore := time.Now().UnixNano()
	engineQuery(t, db, "UPDATE performance_schema.setup_consumers SET ENABLED='NO' WHERE NAME IN ('events_waits_history_long','events_statements_history_long')")
	freezeAfter := time.Now().UnixNano()
	var start, end, wc, sc, wl, sl uint64
	if err := db.QueryRowContext(t.Context(), `SELECT MAX(CASE WHEN SQL_TEXT="SELECT 'yihe_engine_begin'" THEN TIMER_END END),MAX(CASE WHEN SQL_TEXT="SELECT 'yihe_engine_end'" THEN TIMER_START END) FROM performance_schema.events_statements_history_long WHERE CURRENT_SCHEMA=DATABASE()`).Scan(&start, &end); err != nil || end <= start {
		t.Fatalf("engine marker: %v", err)
	}
	if err := db.QueryRowContext(t.Context(), `SELECT (SELECT COUNT(*) FROM performance_schema.events_waits_history_long),(SELECT COUNT(*) FROM performance_schema.events_statements_history_long),@@performance_schema_events_waits_history_long_size,@@performance_schema_events_statements_history_long_size`).Scan(&wc, &sc, &wl, &sl); err != nil || sc >= sl || x.detailed && wc >= wl {
		t.Fatalf("trace history capacity: waits=%d/%d statements=%d/%d err=%v", wc, wl, sc, sl, err)
	}
	engineExport(t, db, filepath.Join(x.dir, "global.tsv"), "SELECT EVENT_NAME,COUNT_STAR,SUM_TIMER_WAIT,MAX_TIMER_WAIT FROM performance_schema.events_waits_summary_global_by_event_name WHERE COUNT_STAR>0 AND (EVENT_NAME LIKE 'wait/synch/%' OR EVENT_NAME LIKE 'wait/io/file/%') ORDER BY SUM_TIMER_WAIT DESC")
	engineExport(t, db, filepath.Join(x.dir, "threads.tsv"), "SELECT w.THREAD_ID,COALESCE(t.NAME,''),w.EVENT_NAME,w.COUNT_STAR,w.SUM_TIMER_WAIT,w.MAX_TIMER_WAIT FROM performance_schema.events_waits_summary_by_thread_by_event_name w LEFT JOIN performance_schema.threads t USING(THREAD_ID) WHERE w.COUNT_STAR>0 AND (w.EVENT_NAME LIKE 'wait/synch/%' OR w.EVENT_NAME LIKE 'wait/io/file/%') ORDER BY w.THREAD_ID,w.EVENT_NAME")
	engineExport(t, db, filepath.Join(x.dir, "statements.tsv"), `SELECT THREAD_ID,EVENT_ID,EVENT_NAME,TIMER_START,TIMER_END,ROWS_AFFECTED,CPU_TIME,LOCK_TIME FROM performance_schema.events_statements_history_long WHERE CURRENT_SCHEMA=DATABASE() AND TIMER_START>=? AND TIMER_END<=? AND (EVENT_NAME IN ('statement/sql/begin','statement/sql/commit','statement/sql/rollback') OR (EVENT_NAME='statement/com/Execute' AND ROWS_AFFECTED>=64)) ORDER BY THREAD_ID,EVENT_ID`, start, end)
	if x.detailed {
		engineExport(t, db, filepath.Join(x.dir, "file-targets.tsv"), `SELECT THREAD_ID,EVENT_ID,COALESCE(NESTING_EVENT_ID,0),COALESCE(NESTING_EVENT_TYPE,''),OPERATION,SUBSTRING_INDEX(COALESCE(OBJECT_NAME,''),'/',-1),COALESCE(NUMBER_OF_BYTES,0),TIMER_WAIT FROM performance_schema.events_waits_history_long WHERE EVENT_NAME LIKE 'wait/io/file/%' AND TIMER_WAIT IS NOT NULL ORDER BY THREAD_ID,EVENT_ID`)
	}
	if x.detailed {
		engineExport(t, db, filepath.Join(x.dir, "waits-full.tsv"), `SELECT THREAD_ID,EVENT_ID,EVENT_NAME,TIMER_START,TIMER_END,COALESCE(NESTING_EVENT_ID,0),COALESCE(NESTING_EVENT_TYPE,''),OPERATION FROM performance_schema.events_waits_history_long WHERE TIMER_START IS NOT NULL AND TIMER_END IS NOT NULL AND (EVENT_NAME LIKE 'wait/synch/%' OR EVENT_NAME LIKE 'wait/io/file/%') ORDER BY THREAD_ID,EVENT_ID`)
	}
	raw, err := json.Marshal(map[string]any{"before": x.before, "after": after, "start_ps": start, "end_ps": end, "wait_history": wc, "wait_capacity": wl, "statement_history": sc, "statement_capacity": sl, "detailed": x.detailed, "wait_reset_before_unix_ns": x.waitResetBefore, "wait_reset_after_unix_ns": x.waitResetAfter, "wait_freeze_before_unix_ns": freezeBefore, "wait_freeze_after_unix_ns": freezeAfter})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(x.dir, "meta.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	t.Logf("MIXED_ENGINE_TRACE waits=%d/%d statements=%d/%d threads=%d/%d", wc, wl, sc, sl, len(x.before), len(after))
}
