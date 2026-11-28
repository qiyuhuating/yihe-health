#!/usr/bin/env python3
"""Analyze isolated fixed-burst MySQL traces without exporting SQL or payloads."""
import argparse
import csv
import importlib.util
import json
from collections import defaultdict
from pathlib import Path
from statistics import mean

spec = importlib.util.spec_from_file_location(
    "pairs", Path(__file__).with_name("classify-prepared-health-pairs.py"))
pairs = importlib.util.module_from_spec(spec)
spec.loader.exec_module(pairs)


def table(path):
    with path.open() as source:
        return list(csv.reader(source, delimiter="\t"))


def quantile(values, p):
    a = sorted(values)
    return a[(len(a)*p+99)//100-1]


def stats(values):
    if not values:
        return {"count": 0}
    return {"count": len(values), "p50_ms": quantile(values,50)/1e9,
            "p99_ms": quantile(values,99)/1e9, "max_ms": max(values)/1e9}


def union_length(intervals):
    merged = []
    for a,b in sorted(intervals):
        if a >= b:
            continue
        if merged and a <= merged[-1][1]:
            merged[-1] = merged[-1][0], max(b,merged[-1][1])
        else:
            merged.append((a,b))
    return sum(b-a for a,b in merged)


def analyze(root, batch, expected, first):
    meta = json.loads((root/"meta.json").read_text())
    rows = table(root/"statements.tsv")
    commits, events = pairs.classify(("\t".join(r[:6]) for r in rows), batch, expected, first)
    by_key = {}
    for th,eid,name,start,end,affected,cpu,lock in rows:
        key = int(th),int(start),int(end)
        if key in by_key:
            raise ValueError("duplicate statement interval")
        by_key[key] = int(eid),int(cpu),int(lock)
    events += [dict(kind="commit",thread=th,start_ps=a,end_ps=b) for th,a,b in commits]
    # Waits and statements have DIFFERENT timer origins and rates. Join
    # only by native event identity, never by cross-clock time containment.
    # Nested waits can be followed through captured WAIT ancestors. Unresolved
    # STAGE / uncaptured ancestors are excluded rather than guessed.
    wait_by_parent = defaultdict(list)
    waits = {}
    file_targets = {}
    if meta["detailed"]:
        for th,eid,name,start,end,parent,ptype,op in table(root/"waits-full.tsv"):
            th,eid,parent,a,b = map(int,(th,eid,parent,start,end))
            if not 0 < a <= b or (th,eid) in waits:
                raise ValueError("invalid wait interval or duplicate ID")
            waits[th,eid] = (a,b,name,parent,ptype,op)
        for th,eid,parent,ptype,op,name,size,duration in table(root/"file-targets.tsv"):
            th,eid,parent,size,duration = map(int,(th,eid,parent,size,duration))
            if (th,eid) not in waits:
                continue  # untimed or outside exported instrument set
            a,b,event,expected_parent,expected_type,expected_op=waits[th,eid]
            if (parent,ptype,op)!=(expected_parent,expected_type,expected_op) or not event.startswith("wait/io/file/") or (th,eid) in file_targets:
                raise ValueError("file target identity mismatch")
            file_targets[th,eid]=(name,op,size,duration)
        for (th,eid),(a,b,name,parent,ptype,op) in waits.items():
            ancestor,kind = parent,ptype
            if ancestor and ancestor >= eid:
                raise ValueError("invalid wait nesting")
            while kind=="WAIT" and (th,ancestor) in waits:
                _,_,_,next_id,kind,_=waits[th,ancestor]
                if next_id and next_id>=ancestor:
                    raise ValueError("cyclic wait ancestry")
                ancestor=next_id
            if kind=="STATEMENT" and ancestor:
                wait_by_parent[th,ancestor].append((a,b,name,ptype=="STATEMENT",op,file_targets.get((th,eid))))
    grouped = defaultdict(list)
    for e in events:
        th,a,b = e["thread"],e["start_ps"],e["end_ps"]
        eid,cpu,lock = by_key[th,a,b]
        if cpu < 0 or lock < 0:
            raise ValueError("invalid CPU or lock timer")
        sync,files = [],[]
        by_name = defaultdict(list)
        direct = []
        by_operation=defaultdict(list)
        targets=defaultdict(lambda:[0,0,0])
        for lo,hi,name,is_direct,op,target in wait_by_parent[th,eid]:
            if target is not None:
                filename,operation,size,duration=target
                v=targets[filename+"."+operation];v[0]+=1;v[1]+=size;v[2]+=duration
            by_operation[name+"."+op].append((lo,hi))
            by_name[name].append((lo,hi))
            (sync if name.startswith("wait/synch/") else files).append((lo,hi))
            if is_direct:
                direct.append((lo,hi))
        grouped[e["kind"]].append(dict(wall=b-a,cpu=cpu,lock=lock,
            sync=union_length(sync),file=union_length(files),
            combined=union_length(sync+files),direct=union_length(direct),
            waits={n:union_length(v) for n,v in by_name.items()},
            operations={n:union_length(v) for n,v in by_operation.items()},targets=dict(targets)))
    result={"detailed":meta["detailed"],"statements":{}}
    for name, records in grouped.items():
        wall=[r["wall"] for r in records]
        tail=[r for r in records if r["wall"]>=quantile(wall,99)]
        m=lambda key:mean(r[key] for r in tail)/1e9
        wait_totals=defaultdict(int)
        op_totals=defaultdict(int)
        def target_totals(items):
            out=defaultdict(lambda:[0,0,0])
            for r in items:
                for n,v in r["targets"].items():
                    for i in range(3):
                        out[n][i]+=v[i]
            return {n:dict(count=v[0],bytes=v[1],sum_ms=v[2]/1e9,mean_ms=v[2]/len(items)/1e9)
                    for n,v in sorted(out.items(),key=lambda x:-x[1][2])}
        for r in tail:
            for n,v in r["waits"].items():
                wait_totals[n]+=v
            for n,v in r["operations"].items():
                op_totals[n]+=v
        result["statements"][name]={"wall":stats(wall),
            "cpu":stats([r["cpu"] for r in records]),
            "cpu_nonzero":sum(r["cpu"]>0 for r in records),
            "cpu_gt_wall":sum(r["cpu"]>r["wall"] for r in records),
            "tail_count":len(tail),
            "tail_mean_wall_ms":m("wall"),"tail_mean_cpu_ms":m("cpu"),
            "tail_mean_lock_time_ms":m("lock"),
            "tail_mean_sync_wait_ms":m("sync"),
            "tail_mean_file_wait_ms":m("file"),
            "tail_mean_combined_wait_ms":m("combined"),
            "tail_mean_direct_nested_wait_ms":m("direct"),
            "tail_mean_non_cpu_ms":mean(max(0,r["wall"]-r["cpu"]) for r in tail)/1e9,
            # CPU time and measured wait intervals are not disjoint (spin).
            # Distinct clocks are approximate: this residual is not scheduler time.
            "tail_mean_approx_unaccounted_ms":mean(max(0,r["wall"]-r["cpu"]-r["combined"]) for r in tail)/1e9,
            "tail_mean_wait_by_instrument_ms":{n:v/len(tail)/1e9 for n,v in sorted(wait_totals.items(),key=lambda x:-x[1])[:15]},
            "tail_mean_wait_by_operation_ms":{n:v/len(tail)/1e9 for n,v in sorted(op_totals.items(),key=lambda x:-x[1])[:15]},
            "file_targets_all":target_totals(records),"file_targets_tail":target_totals(tail)}
    if not meta["detailed"]:
        for v in result["statements"].values():
            for k in list(v):
                if "wait" in k or k.startswith("file_targets") or k == "tail_mean_approx_unaccounted_ms":
                    v[k]=None
    # Foreground wait summary only for threads observed executing the relevant
    # workload statements. Do not count idle background condition waits.
    workload_threads={e["thread"] for e in events}
    foreground=defaultdict(lambda:[0,0,0])
    health_threads={e["thread"] for e in events if e["kind"]=="current_upsert"}
    for th,name,event,count,total,maxwait in table(root/"threads.tsv"):
        if int(th) not in health_threads:
            continue
        v=foreground[event];v[0]+=int(count);v[1]+=int(total);v[2]=max(v[2],int(maxwait))
    result["health_thread_wait_summary"]={n:dict(count=v[0],total_ms=v[1]/1e9,max_ms=v[2]/1e9)
        for n,v in sorted(foreground.items(),key=lambda x:-x[1][1])[:30]}
    # Only match surviving OS threads with identical start ticks. Never infer
    # statement-local runnable delay from a whole-thread interval.
    key=lambda r:(r["thread"],r["tid"],r["start_ticks"])
    before={key(r):r for r in meta["before"]}
    after={key(r):r for r in meta["after"]}
    deltas=[]
    for k in before.keys()&after.keys():
        a,b=before[k],after[k]
        v=[b[n]-a[n] for n in ("run_ns","runnable_ns","slices")]
        if min(v)<0:
            raise ValueError("scheduler counters went backwards")
        deltas.append(dict(thread=b["thread"],name=b["name"],run_ns=v[0],runnable_ns=v[1],slices=v[2]))
    selected=[d for d in deltas if d["thread"] in workload_threads]
    result["scheduler"]={"matched":len(deltas),"before":len(before),"after":len(after),
        "workload_threads":len(workload_threads),"matched_workload_threads":len(selected),
        "workload_run_ms":sum(d["run_ns"] for d in selected)/1e6,
        "workload_runnable_ms":sum(d["runnable_ns"] for d in selected)/1e6,
        "top_runnable_threads":[dict(thread=d["thread"],name=d["name"],run_ms=d["run_ns"]/1e6,runnable_ms=d["runnable_ns"]/1e6,slices=d["slices"]) for d in sorted(deltas,key=lambda d:-d["runnable_ns"])[:10]]}
    return result


if __name__=="__main__":
    p=argparse.ArgumentParser(description=__doc__)
    p.add_argument("root",type=Path)
    p.add_argument("--batch",type=int,default=64)
    p.add_argument("--expected",type=int,required=True)
    p.add_argument("--first-inserts",type=int,required=True)
    a=p.parse_args()
    print(json.dumps(analyze(a.root,a.batch,a.expected,a.first_inserts),indent=2))
