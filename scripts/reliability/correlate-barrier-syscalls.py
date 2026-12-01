#!/usr/bin/env python3
"""Pair P_S waits with same-thread, same-file ordered syscalls in a bounded UTC window.

The clock fit is diagnostic, not an ETW request mapping. Refuse count-mismatched
groups (including redo file renames); retain residuals and unpaired counts.
"""
import argparse
import csv
import json
import re
from collections import defaultdict
from decimal import Decimal
from pathlib import Path
from statistics import median

SYNC = re.compile(r"(\d+\.\d+) (fsync|fdatasync)\(\d+<([^>]+)>\)\s+= 0 <([\d.]+)>$")

def log_file(name):
    return re.fullmatch(r"binlog\.\d+|#ib_redo\d+(?:_tmp)?", name) is not None

def distribution(values):
    v=sorted(values)
    if not v:
        return {"count":0}
    return dict(count=len(v),p50_ms=v[(len(v)+1)//2-1],p99_ms=v[(99*len(v)+99)//100-1],max_ms=v[-1])

def correlate(trace, engine):
    meta=json.loads((engine/"meta.json").read_text())
    lo=meta["wait_reset_after_unix_ns"]
    hi=meta["wait_freeze_before_unix_ns"]
    if not 0<lo<hi:
        raise ValueError("missing UTC brackets")
    threads={}
    for r in meta["before"]+meta["after"]:
        v=(r["tid"],r["start_ticks"])
        if r["thread"] in threads and threads[r["thread"]]!=v:
            raise ValueError("thread identity changed")
        threads[r["thread"]]=v
    targets={}
    with (engine/"file-targets.tsv").open() as f:
        for th,eid,par,typ,op,file,size,dur in csv.reader(f,delimiter="\t"):
            if op=="sync" and log_file(file):
                targets[int(th),int(eid)]=file
    waits=defaultdict(list)
    unknown=0
    with (engine/"waits-full.tsv").open() as f:
        for th,eid,name,start,end,par,typ,op in csv.reader(f,delimiter="\t"):
            k=(int(th),int(eid))
            file=targets.pop(k,None)
            if file is None:
                continue
            if op!="sync" or name not in ("wait/io/file/sql/binlog","wait/io/file/innodb/innodb_log_file"):
                raise ValueError("file wait identity mismatch")
            if k[0] not in threads:
                unknown+=1
                continue
            waits[threads[k[0]][0],file].append((int(start)//1000,int(end)//1000,k[0],k[1],int(par),typ))
    if targets:
        raise ValueError("missing wait rows")
    calls=defaultdict(list)
    for f in trace.glob("sync.*"):
        tid=int(f.suffix[1:])
        for line in f.read_text().splitlines():
            m=SYNC.fullmatch(line)
            if m is None:
                continue
            start=int(Decimal(m[1])*10**9)
            end=start+int(Decimal(m[4])*10**9)
            file=Path(m[3]).name
            if log_file(file) and lo<=start<=end<=hi:
                calls[tid,file].append((start,end,m[2]))
    pairs=[]
    rejected=[]
    for k in sorted(set(waits)|set(calls)):
        a,b=sorted(waits[k]),sorted(calls[k])
        if len(a)!=len(b):
            rejected.append(dict(tid=k[0],file=k[1],waits=len(a),syscalls=len(b)))
            continue
        for x,y in zip(a,b):
            pairs.append(dict(tid=k[0],file=k[1],wait_start_ns=x[0],wait_end_ns=x[1],
                              thread=x[2],event=x[3],parent=x[4],parent_type=x[5],
                              syscall_start_unix_ns=y[0],syscall_end_unix_ns=y[1],syscall=y[2]))
    if len(pairs)<10:
        raise ValueError("too few paired candidates")
    # Estimate affine clock mapping from time-bucket medians. Never assume
    # equal timer origins or equal scale between UTC and P_S timers.
    t0=min(r["wait_start_ns"] for r in pairs)
    u0=min(r["syscall_start_unix_ns"] for r in pairs)
    buckets=defaultdict(list)
    for r in pairs:
        x=r["wait_start_ns"]-t0
        y=r["syscall_start_unix_ns"]-u0
        buckets[x//500_000_000].append((x,y))
    anchors=[(median(v[0] for v in b),median(v[1] for v in b)) for _,b in sorted(buckets.items()) if len(b)>=5]
    if len(anchors)<3:
        raise ValueError("insufficient clock anchors")
    # Theil-Sen fit robust against scheduler stops and sparse bucket outliers.
    slope=median((y2-y1)/(x2-x1) for i,(x1,y1) in enumerate(anchors) for x2,y2 in anchors[i+1:] if x2>x1)
    intercept=median(y-slope*x for x,y in anchors)
    if not .95<slope<1.05:
        raise ValueError("clock scale outside diagnostic tolerance")
    for r in pairs:
        estimate=u0+intercept+slope*(r["wait_start_ns"]-t0)
        r["clock_residual_ms"]=(r["syscall_start_unix_ns"]-estimate)/1e6
        r["syscall_ms"]=(r["syscall_end_unix_ns"]-r["syscall_start_unix_ns"])/1e6
        r["ps_wait_ms"]=(r["wait_end_ns"]-r["wait_start_ns"])/1e6
    groups={}
    for lane in ("redo","binlog"):
        rows=[r for r in pairs if r["file"].startswith("#ib_redo")== (lane=="redo")]
        groups[lane]={"syscall":distribution([r["syscall_ms"] for r in rows]),
                      "ps_wait":distribution([r["ps_wait_ms"] for r in rows]),
                      "clock_residual":distribution([abs(r["clock_residual_ms"]) for r in rows])}
    return dict(window_start_unix_ns=lo,window_end_unix_ns=hi,paired_candidates=len(pairs),
                unknown_thread_waits=unknown,rejected_groups=rejected,
                rejected_waits=sum(r["waits"] for r in rejected),
                rejected_syscalls=sum(r["syscalls"] for r in rejected),
                clock_scale=slope,clock_anchor_count=len(anchors),
                clock_residual=distribution([abs(r["clock_residual_ms"]) for r in pairs]),
                lanes=groups,pairs=sorted(pairs,key=lambda r:r["syscall_start_unix_ns"]))

if __name__=="__main__":
    p=argparse.ArgumentParser(description=__doc__)
    p.add_argument("trace",type=Path)
    p.add_argument("engine",type=Path)
    a=p.parse_args()
    print(json.dumps(correlate(a.trace,a.engine),indent=2))
