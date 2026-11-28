#!/usr/bin/env python3
"""Own a private socket-only MySQL child for native allocation experiments.

Requires unpacked MySQL 8.4 native packages and a compiled internal/health
test binary. Never attaches to or signals a pre-existing server. Preserves
the new directory, witnesses and logs for explicit evidence/cleanup.
"""
import argparse
import json
import os
from pathlib import Path
import subprocess
import time


def run(base, binary, mode):
    root = base / ("allocation-crash" if mode == "crash" else ("allocation-" + mode if mode.startswith("compression-") else "allocation-growth-" + mode))
    root.mkdir(mode=0o700)
    (root / "data").mkdir(mode=0o700)
    env = dict(os.environ, LD_LIBRARY_PATH=str(base/"usr/lib/x86_64-linux-gnu")+":"+str(base/"lib/x86_64-linux-gnu"), GOMAXPROCS="8")
    common = [str(base/"usr/sbin/mysqld"), "--no-defaults",
              "--basedir="+str(base/"usr"), "--datadir="+str(root/"data"),
              "--plugin-dir="+str(base/"usr/lib/mysql/plugin"), "--lc-messages-dir="+str(base/"usr/share/mysql-8.4")]
    subprocess.run(common+["--initialize-insecure", "--log-error="+str(root/"init.log")],
                   env=env, check=True, timeout=90)
    args = common+["--socket="+str(root/"mysql.sock"), "--skip-networking", "--mysqlx=OFF",
                   "--pid-file="+str(root/"mysql.pid"), "--log-error="+str(root/"server.log"),
                   "--secure-file-priv=NULL", "--log-bin="+str(root/"data/binlog"), "--server-id=2",
                   "--innodb-buffer-pool-size=256M", "--innodb-redo-log-capacity=256M",
                   "--innodb-flush-method=O_DIRECT", "--innodb-flush-log-at-trx-commit=1",
                   "--sync-binlog=1", "--binlog-order-commits=ON",
                   "--innodb-extend-and-initialize="+("ON" if mode=="default" else "OFF"),
                   "--binlog-cache-size=131072", "--max-connections=64",
                   "--binlog-transaction-compression="+("ON" if mode=="compression-source" else "OFF"),
                   "--binlog-transaction-compression-level-zstd=3"]
    mysql = [str(base/"usr/bin/mysql"), "--no-defaults", "-uroot", "-S", str(root/"mysql.sock"), "-N"]

    def stop(p):
        if p.poll() is None:
            p.terminate()
            p.wait(timeout=30)

    def start():
        p = subprocess.Popen(args, env=env)
        try:
            for _ in range(120):
                if p.poll() is not None:
                    raise RuntimeError("mysqld exited")
                r = subprocess.run(mysql+["-e", "SELECT @@datadir"],
                                   env=env, capture_output=True, text=True, timeout=3)
                if r.returncode==0 and r.stdout.strip()==str(root/"data")+"/":
                    return p
                time.sleep(.25)
            raise RuntimeError("startup timeout")
        except BaseException:
            stop(p)
            raise

    p = start()
    w = None
    try:
        if mode != "compression-target":
            subprocess.run(mysql+["-e","CREATE DATABASE yihe_crash_probe CHARACTER SET utf8mb4 COLLATE utf8mb4_bin"],
                           env=env, check=True, timeout=20)
        testenv = dict(env, YIHE_ALLOCATION_CRASH_ROOT=str(root))
        if mode == "crash":
            cmd = [str(binary), "-test.run", "^TestNativeAllocationCrashRecovery$", "-test.v", "-test.timeout=240s"]
            with (root/"write.log").open("w") as f:
                w = subprocess.Popen(cmd, env=dict(testenv,YIHE_ALLOCATION_CRASH_MODE="write"),
                                     stdout=f, stderr=subprocess.STDOUT)
                for _ in range(480):
                    if (root/"armed").exists():
                        break
                    if w.poll() is not None:
                        raise RuntimeError("writer exited before arming")
                    time.sleep(.25)
                else:
                    raise RuntimeError("writer readiness timeout")
                if p.poll() is not None or int((root/"mysql.pid").read_text()) != p.pid:
                    raise RuntimeError("not the owned live child")
                argv = Path(f"/proc/{p.pid}/cmdline").read_bytes().split(b"\0")
                if ("--datadir="+str(root/"data")).encode() not in argv:
                    raise RuntimeError("wrong child data directory")
                print("CRASH_CHILD_ARMED",p.pid,flush=True)
                p.kill()
                if p.wait(timeout=15)!=-9 or w.wait(timeout=60)!=0:
                    raise RuntimeError("unexpected crash/writer exit")
            p = start()
            with (root/"recover.log").open("w") as f:
                subprocess.run(cmd,env=dict(testenv,YIHE_ALLOCATION_CRASH_MODE="recover"),stdout=f,stderr=subprocess.STDOUT,check=True,timeout=240)
            print((root/"recover.log").read_text(),flush=True)
        elif mode.startswith("compression-"):
            if mode == "compression-target":
                source=base/"allocation-compression-source"/"data"
                logs=sorted(source.glob("binlog.[0-9]*"))
                if not logs:
                    raise ValueError("missing source binlogs")
                with (root/"mysqlbinlog.log").open("w") as errors:
                    reader=subprocess.Popen([str(base/"usr/bin/mysqlbinlog"),"--no-defaults","--verify-binlog-checksum","--skip-gtids",*map(str,logs)],env=env,stdout=subprocess.PIPE,stderr=errors)
                    try:
                        subprocess.run(mysql,env=env,stdin=reader.stdout,stdout=errors,stderr=errors,check=True,timeout=180)
                        if reader.wait(timeout=30)!=0:
                            raise RuntimeError("mysqlbinlog decode failed")
                    finally:
                        reader.stdout.close()
                        if reader.poll() is None:
                            reader.terminate()
                            reader.wait(timeout=10)
                print("BINLOG_REPLAY_COMPLETE",sum(p.stat().st_size for p in logs),flush=True)
            with (root/"replay.log").open("w") as f:
                subprocess.run([str(binary),"-test.run","^TestBinlogCompressionReplay$","-test.v","-test.timeout=240s"],
                               env=dict(testenv,YIHE_BINLOG_REPLAY_MODE=mode.removeprefix("compression-")),
                               stdout=f,stderr=subprocess.STDOUT,check=True,timeout=240)
            print((root/"replay.log").read_text(),flush=True)
        else:
            with (root/"growth.log").open("w") as f:
                subprocess.run([str(binary),"-test.run","^TestNativeAllocationGrowth$","-test.v","-test.timeout=240s"],
                               env=dict(testenv,YIHE_ALLOCATION_GROWTH=mode),
                               stdout=f,stderr=subprocess.STDOUT,check=True,timeout=240)
            print((root/"growth.log").read_text(),flush=True)
    finally:
        if w is not None and w.poll() is None:
            w.terminate()
            w.wait(timeout=10)
        stop(p)
    files = [str(root/"data/yihe_crash_probe"/f"{table}.ibd") for table in ("health_sample","health_change")]
    with (root/"filefrag.txt").open("w") as f:
        subprocess.run(["filefrag","-v",*files],stdout=f,stderr=subprocess.STDOUT,check=True,timeout=15)
    print("ALLOCATION_COMPLETE",mode,flush=True)
    return root


if __name__=="__main__":
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument("base",type=Path)
    parser.add_argument("binary",type=Path)
    parser.add_argument("--mode",choices=("crash","growth","compression"),required=True)
    a=parser.parse_args()
    base,binary=a.base.resolve(strict=True),a.binary.resolve(strict=True)
    if a.mode=="crash":
        run(base,binary,"crash")
    elif a.mode=="compression":
        run(base,binary,"compression-source")
        run(base,binary,"compression-target")
        print("COMPRESSED_BINLOG_WITNESSES_MATCH",flush=True)
    else:
        default=run(base,binary,"default")
        allocated=run(base,binary,"allocated")
        if json.loads((default/"growth-witness.json").read_text()) != json.loads((allocated/"growth-witness.json").read_text()):
            raise ValueError("growth arms differ logically")
        print("GROWTH_WITNESSES_MATCH",flush=True)
