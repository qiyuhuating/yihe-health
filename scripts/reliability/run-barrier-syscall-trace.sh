#!/usr/bin/env bash
# Private retained test instance only; never attach to an existing mysqld.
set -euo pipefail
root=$(realpath "${1:?isolated test root}")
binary=$(realpath "${2:?compiled handler test}")
name="${3:?new trace name}"
[[ "$name" =~ ^barrier-syscall-[a-zA-Z0-9_-]+$ ]]
[[ "$root" == /tmp/yihe-* && -d "$root/data" && -f "$root/pristine.json" ]]
test ! -e "$root/mysql.sock"
test ! -e "$root/mysql.pid"
trace="$root/$name"
mkdir -m 700 "$trace"
strace="$root/trace-tools/usr/bin/strace"
test -x "$strace"
export LD_LIBRARY_PATH="$root/usr/lib/x86_64-linux-gnu:$root/lib/x86_64-linux-gnu"
export PATH="$root/usr/bin:$PATH"
mysql="$root/usr/bin/mysql"
admin="$root/usr/bin/mysqladmin"
server="$root/usr/sbin/mysqld"
"$strace" --seccomp-bpf -ff -ttt -T -yy -s 128 -e trace=fsync,fdatasync -o "$trace/sync" \
 "$server" --no-defaults --basedir="$root/usr" --datadir="$root/data" --socket="$root/mysql.sock" --skip-networking --mysqlx=OFF --pid-file="$root/mysql.pid" --log-error="$trace/server.log" --secure-file-priv=NULL --log-bin="$root/data/binlog" --server-id=1 --innodb-buffer-pool-size=256M --innodb-redo-log-capacity=256M --innodb-flush-method=O_DIRECT --innodb-flush-log-at-trx-commit=1 --sync-binlog=1 --binlog-order-commits=ON --innodb-doublewrite=ON --innodb-extend-and-initialize=OFF --binlog-cache-size=131072 --binlog-transaction-compression=OFF --innodb-log-writer-threads=ON --max-connections=64 --plugin-dir="$root/usr/lib/mysql/plugin" --lc-messages-dir="$root/usr/share/mysql-8.4" --performance-schema-events-waits-history-long-size=1000000 --performance-schema-events-statements-history-long-size=100000 --performance-schema-max-thread-instances=256 2>"$trace/tracer.stderr" &
child=$!
owned=0
cleanup(){
 if [[ "$owned" == 1 ]]; then
  "$admin" --no-defaults -uroot -S "$root/mysql.sock" shutdown
  wait "$child"
 fi
}
trap cleanup EXIT
for i in $(seq 1 120); do
 kill -0 "$child" 2>/dev/null || { echo 'traced server exited'; exit 1; }
 if [[ -S "$root/mysql.sock" && -f "$root/mysql.pid" ]]; then
  if [[ "$("$mysql" --no-defaults -uroot -S "$root/mysql.sock" -N -e 'SELECT @@datadir' 2>/dev/null)" == "$root/data/" ]]; then
   pid=$(cat "$root/mysql.pid")
   [[ "$(awk '/^PPid:/{print $2}' "/proc/$pid/status")" == "$child" ]]
   owned=1
   break
  fi
 fi
 sleep .25
done
[[ "$owned" == 1 ]]
export GOMAXPROCS=8 TEST_MYSQL_DSN="root@unix($root/mysql.sock)/?parseTime=true" TEST_MYSQL_SHARED_FIXTURE="$root/pristine.json" MIXED_STORAGE_ROOT="$root"
export RUN_MIXED_SOS_AB=1 MIXED_SOS_AUTH=1 MIXED_FIXED_ARRIVALS=1 MIXED_TRACE_PHASES=1 MIXED_TRACE_SYNC=1 MIXED_SOS_WORKERS=8 YIHE_SOS_PRIORITY=1 MIXED_SOS_WARM_LATEST=1 MIXED_GROUP_BURSTS=1 YIHE_REQUIRE_SIGNED_DEVICE=1 HEALTH_LATE_DEVICE_LOCK=0 YIHE_HEALTH_GROUP=0 MIXED_HEALTH_LIMIT=8 MIXED_AUTOEXTEND=large MIXED_STORAGE_TUNING=combined MIXED_STORAGE_PREALLOCATE=reserve MIXED_BINLOG_COMPRESSION=off MIXED_PS_FILE_MODE=1 MIXED_ENGINE_DETAIL=1 MIXED_ENGINE_TRACE="$root/$name-engine"
unset MIXED_PHYSICAL_WRITE MIXED_TX_LIMIT MIXED_START_FEEDBACK MIXED_EXISTING_UPDATE MIXED_PAGE_LOCALITY MIXED_COMPACT_HISTORY MIXED_LATEST_REFERENCE MIXED_COMMIT_FEEDBACK MIXED_PS_FILE_TRACE MIXED_BINLOG_BATCH
"$mysql" --no-defaults -uroot -S "$root/mysql.sock" -e 'FLUSH BINARY LOGS'
date -u +%s.%N > "$trace/test-start-utc"
cat /sys/block/sdd/stat > "$trace/disk-before"
"$binary" -test.run '^TestMixedSOSLatencyAB$' -test.v -test.timeout=120s > "$trace/test.log" 2>&1
cat /sys/block/sdd/stat > "$trace/disk-after"
date -u +%s.%N > "$trace/test-end-utc"
tail -2 "$trace/test.log"
