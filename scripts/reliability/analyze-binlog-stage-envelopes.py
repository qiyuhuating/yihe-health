#!/usr/bin/env python3
"""Measure native wait-clock phase envelopes, not mutex hold times."""
import argparse
import csv
import json
from bisect import bisect_left, bisect_right
from collections import defaultdict
from pathlib import Path
from statistics import mean

PREFIX = "wait/synch/mutex/sql/MYSQL_BIN_LOG::"
REDO = "wait/io/file/innodb/innodb_log_file"
BINLOG = "wait/io/file/sql/binlog"


def summary(values):
    if not values:
        return {"count": 0}
    a = sorted(values)
    return {"count": len(a), "mean_ms": mean(a)/1e9,
            "p50_ms": a[(len(a)+1)//2-1]/1e9,
            "p99_ms": a[(99*len(a)+99)//100-1]/1e9, "max_ms": a[-1]/1e9}


def union(intervals):
    merged = []
    for a,b in sorted(intervals):
        if a>=b:
            continue
        if merged and a<=merged[-1][1]:
            merged[-1]=(merged[-1][0],max(b,merged[-1][1]))
        else:
            merged.append((a,b))
    return merged


def covered(intervals, a, b):
    return sum(max(0,min(b,hi)-max(a,lo)) for lo,hi in intervals)


def analyze(rows):
    parents=defaultdict(list)
    redo_syncs=[]
    binlog_syncs=[]
    for th,eid,name,start,end,parent,ptype,op in rows:
        a,b=int(start),int(end)
        if not 0<a<=b:
            raise ValueError("invalid wait interval")
        if ptype=="STATEMENT" and int(parent)>0:
            parents[(int(th),int(parent))].append((a,b,name,op))
        if name==REDO and op=="sync":
            redo_syncs.append((a,b))
        if name==BINLOG and op=="sync":
            binlog_syncs.append((a,b))
    envelopes=defaultdict(list)
    rejected=defaultdict(int)
    for key,events in parents.items():
        locks={k:[] for k in ("LOCK_log","LOCK_sync","LOCK_commit")}
        for a,b,name,op in events:
            if name.startswith(PREFIX) and name.removeprefix(PREFIX) in locks:
                locks[name.removeprefix(PREFIX)].append((a,b))
        for label,first,second in (("flush","LOCK_log","LOCK_sync"),("sync","LOCK_sync","LOCK_commit")):
            if not locks[first]:
                continue
            if len(locks[first])!=1 or len(locks[second])!=1:
                rejected[label]+=1
                continue
            lo,hi=locks[first][0][1],locks[second][0][0]
            if lo>hi:
                rejected[label]+=1
                continue
            # Restrict direct I/O to this statement's same-thread wait events.
            # Wait and statement timers have different origins: never join
            # by a cross-clock interval.
            entry={"parent":key,"wall_ps":hi-lo}
            for n,instrument,op in (("redo_sync_ps",REDO,"sync"),("redo_write_ps",REDO,"write"),
                                     ("binlog_sync_ps",BINLOG,"sync"),("binlog_write_ps",BINLOG,"write")):
                entry[n]=covered(union((a,b) for a,b,event,kind in events if event==instrument and kind==op),lo,hi)
            envelopes[label].append(entry)
    result={"rejected_envelopes":dict(rejected),"phases":{}}
    for label,records in envelopes.items():
        wall=[r["wall_ps"] for r in records]
        threshold=sorted(wall)[(99*len(wall)+99)//100-1]
        tail=[r for r in records if r["wall_ps"]>=threshold]
        result["phases"][label]={"wall":summary(wall),"tail_count":len(tail),
            "tail_means_ms":{k:mean(r[k] for r in tail)/1e9 for k in records[0] if k.endswith("_ps")},
            "total_direct_redo_sync_ms":sum(r["redo_sync_ps"] for r in records)/1e9,
            "total_direct_binlog_sync_ms":sum(r["binlog_sync_ps"] for r in records)/1e9}
    # Same wait timer domain, across threads. Association only, not causality.
    redo_union=union(redo_syncs)
    starts=[a for a,b in redo_union]; ends=[b for a,b in redo_union]
    overlap=[]; separate=[]
    for a,b in binlog_syncs:
        lo=bisect_right(ends,a)
        hi=bisect_left(starts,b)
        (overlap if lo<hi else separate).append(b-a)
    result["redo_sync"]=summary([b-a for a,b in redo_syncs])
    result["binlog_sync"]=summary([b-a for a,b in binlog_syncs])
    result["binlog_sync_overlaps_redo"]=summary(overlap)
    result["binlog_sync_no_redo_overlap"]=summary(separate)
    return result


if __name__=="__main__":
    p=argparse.ArgumentParser(description=__doc__)
    p.add_argument("root",type=Path)
    a=p.parse_args()
    with (a.root/"waits-full.tsv").open() as f:
        print(json.dumps(analyze(csv.reader(f,delimiter="\t")),indent=2))
