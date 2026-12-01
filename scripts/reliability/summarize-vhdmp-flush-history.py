#!/usr/bin/env python3
"""Validate VHDMP Event 300 histogram counts and singleton durations."""
import argparse
import json
from pathlib import Path

BOUNDS=(.128,.256,.512,1,4,16,64,128,256,512,1000,5000,10000,20000,30000,None)

def summarize(events):
    result=[]
    seen=set()
    for e in events:
        if e["id"]!=300 or e["record"] in seen:
            raise ValueError("wrong or duplicate event")
        seen.add(e["record"])
        f={x["name"]:x["value"] for x in e["fields"]}
        if f["IoTypeStr"]!="Flush":
            raise ValueError("not Flush")
        c=[int(f[f"IoCount{i}"]) for i in range(16)]
        t=[int(f[f"TotalTimeNs{i}"]) for i in range(16)]
        n=int(f["TotalIoCount"])
        if n<=0 or sum(c)!=n or min(c+t)<0:
            raise ValueError("invalid count")
        for i,(count,total) in enumerate(zip(c,t)):
            if not count:
                if total: raise ValueError("empty bucket with elapsed time")
                continue
            avg=total/count/1e6
            if (i and avg<BOUNDS[i-1]) or (BOUNDS[i] is not None and avg>BOUNDS[i]):
                raise ValueError("bucket mean outside bounds")
        q=next(BOUNDS[i] for i in range(16) if sum(c[:i+1])*100>=99*n)
        result.append(dict(utc=e["utc"],record=e["record"],snapshot=f["SnapshotId"],count=n,
                    average_ms=int(f["AverageLatencyNs"])/1e6,interval=f["IntervalDurationStr"],p99_upper_ms=q,
                    over_16ms=sum(c[6:]),over_64ms=sum(c[7:]),over_128ms=sum(c[8:]),
                    over_256ms=sum(c[9:]),over_512ms=sum(c[10:]),over_1000ms=sum(c[11:]),
                    single_event_durations_ms=[t[i]/1e6 for i in range(7,16) if c[i]==1],
                    max_bucket_ms=next(BOUNDS[i] for i in range(15,-1,-1) if c[i])))
    if not result: raise ValueError("no records")
    return result

if __name__=="__main__":
    p=argparse.ArgumentParser(description=__doc__)
    p.add_argument("events",type=Path)
    a=p.parse_args()
    print(json.dumps(summarize(json.loads(a.events.read_text(encoding="utf-8-sig"))),indent=2))
