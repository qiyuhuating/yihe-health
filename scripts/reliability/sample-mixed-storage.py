#!/usr/bin/env python3
"""Bounded read-only guest sampler; buffer observations until workload ends."""
import argparse
import json
import time
from pathlib import Path

def process_start(pid):
    return (Path("/proc")/str(pid)/"stat").read_text().rsplit(")",1)[1].split()[19]

def snapshot(stat, proc):
    wall=time.time_ns()
    mono=time.monotonic_ns()
    disk=list(map(int,stat.read_text().split()))
    if len(disk)<17:
        raise ValueError("no completed flush counters")
    io={k:int(v) for k,v in (line.split(":") for line in (proc/"io").read_text().splitlines())}
    return dict(unix_ns=wall,monotonic_ns=mono,disk=disk,
                mysqld_write_bytes=io["write_bytes"],mysqld_wchar=io["wchar"],
                mysqld_cancelled_write_bytes=io["cancelled_write_bytes"])

def capture(stat,pid,stop,seconds):
    proc=Path("/proc")/str(pid)
    identity=process_start(pid)
    rows=[]
    deadline=time.monotonic()+seconds
    while time.monotonic()<deadline:
        if process_start(pid)!=identity:
            raise ValueError("PID reused")
        rows.append(snapshot(stat,proc))
        if stop.exists():break
        time.sleep(.25)
    return dict(pid=pid,start_ticks=identity,device=str(stat),samples=rows,
                completed=stop.exists())

if __name__=="__main__":
    p=argparse.ArgumentParser(description=__doc__)
    p.add_argument("--disk-stat",type=Path,required=True)
    p.add_argument("--pid",type=int,required=True)
    p.add_argument("--stop-file",type=Path,required=True)
    p.add_argument("--seconds",type=int,default=180)
    a=p.parse_args()
    if not 1<=a.seconds<=600:p.error("bounded observation only")
    print(json.dumps(capture(a.disk_stat,a.pid,a.stop_file,a.seconds)))
