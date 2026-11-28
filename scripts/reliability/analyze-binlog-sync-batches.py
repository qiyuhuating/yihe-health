#!/usr/bin/env python3
"""Reconcile binlog Xid byte boundaries against captured file writes and syncs.

A sync boundary gives a conservative eligible byte frontier. Writes that
overlap a sync are ambiguous, not assigned to an internal MySQL queue.
"""
import argparse
import csv
import json
import struct
from bisect import bisect_right
from collections import Counter
from pathlib import Path


def reconcile(boundaries, operations):
    start, end = boundaries["start"], boundaries["end"]
    xids = boundaries["xids"]
    if not xids or xids != sorted(set(xids)) or not start < xids[0] <= xids[-1] <= end:
        raise ValueError("invalid Xid boundaries")
    writes = sorted((a,b,n) for a,b,op,n in operations if op=="write")
    syncs = sorted((a,b) for a,b,op,n in operations if op=="sync")
    if not writes or not syncs or any(a>b or n<=0 for a,b,n in writes):
        raise ValueError("missing/invalid file operations")
    if any(x[1]>y[0] for x,y in zip(writes,writes[1:])):
        raise ValueError("overlapping writes: append order not established")
    if any(a>b for a,b in syncs) or any(x[1]>y[0] for x,y in zip(syncs,syncs[1:])):
        raise ValueError("overlapping syncs: no serial frontier")
    if sum(n for a,b,n in writes)!=end-start:
        raise ValueError("file write byte total does not reconcile with binlog offsets")
    offsets=[start]
    for a,b,n in writes:
        offsets.append(offsets[-1]+n)
    starts=[a for a,b,n in writes]
    ends=[b for a,b,n in writes]
    prev_lo=prev_hi=0
    exact=Counter()
    intervals=[]
    for a,b in syncs:
        lo=bisect_right(xids,offsets[bisect_right(ends,a)])
        hi=bisect_right(xids,offsets[bisect_right(starts,b)])
        if lo<prev_lo or hi<prev_hi or hi<lo:
            raise ValueError("nonmonotonic frontier")
        minimum=max(0,lo-prev_hi)
        maximum=hi-prev_lo
        if minimum==maximum:
            exact[minimum]+=1
        intervals.append({"sync_start_ps":a,"sync_end_ps":b,
            "eligible_xid_lower":lo,"eligible_xid_upper":hi,
            "new_xid_lower":minimum,"new_xid_upper":maximum,
            "unambiguous_xid_end_offsets":xids[prev_hi:lo]})
        prev_lo,prev_hi=lo,hi
    return {"xid_count":len(xids),"write_bytes":end-start,"writes":len(writes),
            "syncs":len(syncs),"confirmed_final_frontier":prev_lo,
            "possible_final_frontier":prev_hi,"exact_interval_histogram":dict(exact),
            "ambiguous_intervals":sum(r["new_xid_lower"]!=r["new_xid_upper"] for r in intervals),
            "unambiguous_membership_count":sum(len(r["unambiguous_xid_end_offsets"]) for r in intervals),
            "intervals":intervals}


def read_transaction_ranges(boundaries, binlog):
    """Recover GTID/Xid ranges from event headers only, no row payload reads."""
    if binlog.name!=boundaries["file"]:
        raise ValueError("wrong binlog filename")
    pos, end = boundaries["start"], boundaries["end"]
    ranges=[]
    begin=None
    with binlog.open("rb") as f:
        if f.read(4)!=b"\xfebin":
            raise ValueError("unsupported binlog magic")
        while pos<end:
            f.seek(pos)
            header=f.read(19)
            if len(header)!=19:
                raise ValueError("truncated binlog header")
            _,kind,_,size,next_pos,_=struct.unpack("<IBIIIH",header)
            if size<19 or next_pos!=pos+size or next_pos>end:
                raise ValueError("invalid binlog event boundary")
            if kind in (33,34):  # GTID / ANONYMOUS_GTID
                begin=pos
            if kind in (16,40):  # XID or physical TRANSACTION_PAYLOAD (verified inner Xid by SQL exporter)
                if begin is None:
                    raise ValueError("Xid missing preceding GTID")
                ranges.append([begin,next_pos])
                begin=None
            pos=next_pos
    if [b for _,b in ranges]!=boundaries["xids"]:
        raise ValueError("binlog header Xids disagree with SHOW BINLOG EVENTS")
    return ranges


def write_parent_groups(boundaries, writes, ranges):
    """Exact contiguous write-parent membership, NOT internal sync queue membership."""
    if [b for _,b in ranges]!=boundaries["xids"] or any(a>=b for a,b in ranges):
        raise ValueError("invalid transaction ranges")
    if any(x[1]>y[0] for x,y in zip(ranges,ranges[1:])):
        raise ValueError("overlapping transaction ranges")
    pos=boundaries["start"]
    spans=[]
    for start,end,n,parent in sorted(writes):
        if parent[2]!="STATEMENT" or parent[1]<=0:
            raise ValueError("unknown write parent")
        if spans and spans[-1]["parent"]==parent:
            spans[-1]["end"]=pos+n
        else:
            spans.append({"start":pos,"end":pos+n,"parent":parent,"xid_end_offsets":[]})
        pos+=n
    if pos!=boundaries["end"]:
        raise ValueError("parent write byte mismatch")
    idx=0
    unresolved=[]
    for a,b in ranges:
        while idx<len(spans) and spans[idx]["end"]<=a:
            idx+=1
        if idx<len(spans) and spans[idx]["start"]<=a and b<=spans[idx]["end"]:
            spans[idx]["xid_end_offsets"].append(b)
        else:
            unresolved.append([a,b])
    histogram=Counter(len(s["xid_end_offsets"]) for s in spans)
    return {"span_count":len(spans),"histogram":dict(histogram),
            "assigned_xids":sum(len(s["xid_end_offsets"]) for s in spans),
            "unresolved_ranges":unresolved,"spans":spans}


def analyze(root, binlog=None):
    boundaries=json.loads((root/"binlog-boundaries.json").read_text())
    targets={}
    with (root/"file-targets.tsv").open() as f:
        for th,eid,parent,ptype,op,file,size,duration in csv.reader(f,delimiter="\t"):
            if file==boundaries["file"] and op in ("write","sync"):
                targets[int(th),int(eid)]=(op,int(size),(int(th),int(parent),ptype))
    ops=[]
    writes=[]
    with (root/"waits-full.tsv").open() as f:
        for th,eid,name,start,end,parent,ptype,op in csv.reader(f,delimiter="\t"):
            key=(int(th),int(eid))
            if key in targets:
                kind,size,parent_identity=targets.pop(key)
                if kind!=op or name!="wait/io/file/sql/binlog":
                    raise ValueError("file event identity mismatch")
                ops.append((int(start),int(end),op,size))
                if op=="write":
                    writes.append((int(start),int(end),size,parent_identity))
    if targets:
        raise ValueError("missing native wait intervals")
    result=reconcile(boundaries,ops)
    ranges=boundaries.get("ranges")
    if binlog is not None:
        recovered=read_transaction_ranges(boundaries,binlog)
        if ranges is not None and recovered!=ranges:
            raise ValueError("exported ranges differ from headers")
        ranges=recovered
    if ranges is not None:
        result["write_parent_groups"]=write_parent_groups(boundaries,writes,ranges)
    return result


if __name__=="__main__":
    p=argparse.ArgumentParser(description=__doc__)
    p.add_argument("root",type=Path)
    p.add_argument("--binlog-file",type=Path)
    a=p.parse_args()
    print(json.dumps(analyze(a.root,a.binlog_file),indent=2))
