#!/usr/bin/env python3
"""A/A and guest block counters: never equate device means with COMMIT P99."""
import argparse
import csv
import json
from pathlib import Path
from statistics import mean


def disk_delta(before, after):
    a=list(map(int,before.read_text().split()))
    b=list(map(int,after.read_text().split()))
    if len(a)<17 or len(a)!=len(b):
        raise ValueError("missing Linux flush counters")
    n=b[15]-a[15]
    ms=b[16]-a[16]
    sectors=b[6]-a[6]
    if min(n,ms,sectors)<0:
        raise ValueError("counter reset")
    return dict(disk_flushes=n,disk_flush_ms=ms,
                disk_flush_mean_ms=ms/n if n else None,disk_write_bytes=sectors*512)


def summarize(root):
    out={}
    for arm in ("A1","A2","A3","A4"):
        f=root/f"barrier-{arm}.log"
        s=f.read_text()
        if "\nPASS\n" not in s:
            raise ValueError("incomplete A/A arm")
        r={}
        for line in s.splitlines():
            if "MIXED_PHYSICAL_WRITE " in line:
                d=json.loads(line.split("MIXED_PHYSICAL_WRITE ",1)[1])
                h=sorted((int(k),v) for k,v in d["traffic"]["schema_commit_histogram_ps_upper"].items())
                n=sum(v for _,v in h)
                if n<=0:raise ValueError("missing commit histogram")
                c=0
                for upper,count in h:
                    c+=count
                    if c*100>=n*99:
                        r["commit_p99_upper_ms"]=upper/1e9
                        break
            if "MIXED_SOS_AB " in line:
                d=json.loads(line.split("MIXED_SOS_AB ",1)[1])
                r.update(health_p99_ms=d["health"]["p99_ms"],sos_p99_ms=d["sos"]["p99_ms"],
                         health=d["health_count"],sos=d["sos_count"],rate=d["health_samples_per_second"])
        r.update(disk_delta(f.with_suffix(".disk-before"),f.with_suffix(".disk-after")))
        r["start"]=f.with_suffix(".start").read_text().strip()
        r["end"]=f.with_suffix(".end").read_text().strip()
        out[arm]=r
    probes={}
    for name in ("barrier-probe","barrier-warm"):
        rows=[json.loads(l) for l in (root/(name+".jsonl")).read_text().splitlines()]
        if [r["mode"] for r in rows]!=["serial","concurrent","concurrent","serial"]:
            raise ValueError("incomplete probe ABBA")
        if len({(r["rounds"],r["bytes_written"]) for r in rows})!=1:
            raise ValueError("probe workload mismatch")
        m={}
        for lane in ("redo","binlog"):
            a=mean(rows[i]["files"][lane]["sync"]["p99_ms"] for i in (0,3))
            b=mean(rows[i]["files"][lane]["sync"]["p99_ms"] for i in (1,2))
            m[lane]=dict(serial_p99_ms=a,concurrent_p99_ms=b,change_percent=(b/a-1)*100)
        probes[name]=dict(arms=rows,comparison=m,serial_wall_ms=mean(rows[i]["wall_ms"] for i in (0,3)),concurrent_wall_ms=mean(rows[i]["wall_ms"] for i in (1,2)))
    rows=list(csv.DictReader((root/"barrier-host-counters.csv").open(encoding="utf-8-sig")))
    intervals=[]
    for a,b in zip(rows,rows[1:]):
        f=int(b["frequency"])
        n=int(b["write_count"])-int(a["write_count"])
        w=int(b["write_ticks"])-int(a["write_ticks"])
        dt=(int(b["ticks"])-int(a["ticks"]))/f
        size=int(b["write_bytes"])-int(a["write_bytes"])
        if min(n,w,size)<0 or dt<=0 or int(a["frequency"])!=f:
            raise ValueError("host counter reset")
        intervals.append(dict(utc=b["utc"],seconds=dt,writes=n,bytes=size,
                              avg_write_ms=w/f/n*1000 if n else None,queue=int(b["queue"])))
    total=sum(r["writes"] for r in intervals)
    host=dict(samples=len(rows),start=rows[0]["utc"],end=rows[-1]["utc"],
              total_writes=total,total_bytes=sum(r["bytes"] for r in intervals),
              weighted_mean_ms=sum(r["avg_write_ms"]*r["writes"] for r in intervals if r["avg_write_ms"] is not None)/total,
              max_interval_mean_ms=max(r["avg_write_ms"] for r in intervals if r["avg_write_ms"] is not None),
              max_snapshot_queue=max(int(r["queue"]) for r in rows),intervals=intervals)
    return dict(aa=out,probes=probes,host=host)


if __name__=="__main__":
    p=argparse.ArgumentParser(description=__doc__)
    p.add_argument("root",type=Path)
    a=p.parse_args()
    print(json.dumps(summarize(a.root),indent=2))
