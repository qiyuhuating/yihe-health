#!/usr/bin/env python3
"""Report high-latency guest intervals with overlapping host context.

Block-device means and process logical I/O counters are not individual
Flush latency or physical per-process disk attribution.
"""
import argparse
import json
from datetime import datetime
from pathlib import Path

def stamp(s):
    dt=datetime.fromisoformat(s.strip())
    if dt.tzinfo is None:raise ValueError("missing UTC offset")
    return int(dt.timestamp()*1e9)

def guest_windows(samples):
    valid=[]
    invalid=[]
    for a,b in zip(samples,samples[1:]):
        dt=(b["monotonic_ns"]-a["monotonic_ns"])/1e9
        elapsed=(b["unix_ns"]-a["unix_ns"])/1e9
        n=b["disk"][15]-a["disk"][15]
        ms=b["disk"][16]-a["disk"][16]
        sectors=b["disk"][6]-a["disk"][6]
        write=b["mysqld_write_bytes"]-a["mysqld_write_bytes"]
        if not 0<dt<=1 or abs(dt-elapsed)>.05 or min(n,ms,sectors,write)<0:
            invalid.append(b["unix_ns"])
            continue
        valid.append(dict(start_ns=a["unix_ns"],end_ns=b["unix_ns"],seconds=dt,
                          flushes=n,flush_ms=ms,flush_mean_ms=ms/n if n else None,
                          guest_write_bytes=sectors*512,mysqld_write_bytes=write,
                          high_latency=n>=10 and ms/n>2))
    return valid,invalid

def host_windows(samples):
    valid=[]
    invalid=[]
    for a,b in zip(samples,samples[1:]):
        f=int(b["frequency"])
        dt=(int(b["ticks"])-int(a["ticks"]))/f if f else 0
        n=int(b["write_count"])-int(a["write_count"])
        ticks=int(b["write_ticks"])-int(a["write_ticks"])
        written=int(b["write_bytes"])-int(a["write_bytes"])
        start,end=stamp(a["utc"]),stamp(b["utc"])
        if dt<=0 or end<=start or f!=int(a["frequency"]) or min(n,ticks,written)<0:
            invalid.append(end)
            continue
        avg=ticks/f*1000/n if n else None
        valid.append(dict(start_ns=start,end_ns=end,write_mean_ms=avg,
                          write_count=n,write_bytes=written,queue=int(b["queue"]),
                          high_write_latency=avg is not None and avg>.5,
                          logical_process_writes=b["top_io"]))
    return valid,invalid

def analyze(root):
    d=json.loads((root/"guest-counters.json").read_text())
    guest,invalid=guest_windows(d["samples"])
    hostfile=root/"host-process-counters.json"
    host,bad=host_windows(json.loads(hostfile.read_text(encoding="utf-8-sig"))) if hostfile.exists() else ([],[])
    arms={}
    for arm in ("A1","B1","B2","A2"):
        start=stamp((root/f"{arm}.start").read_text())
        end=stamp((root/f"{arm}.end").read_text())
        rows=[r for r in guest if start<=r["start_ns"] and r["end_ns"]<=end]
        high=[r for r in rows if r["high_latency"]]
        n=sum(r["flushes"] for r in rows)
        overlaps=[h for h in host if any(h["start_ns"]<r["end_ns"] and r["start_ns"]<h["end_ns"] for r in high)]
        contained=[h for h in host if start<=h["start_ns"] and h["end_ns"]<=end]
        arms[arm]=dict(guest_windows=len(rows),guest_covered_seconds=sum(r["seconds"] for r in rows),
                       arm_seconds=(end-start)/1e9,flushes=n,
                       mean_flush_ms=sum(r["flush_ms"] for r in rows)/n if n else None,
                       high_windows=len(high),high_window_flushes=sum(r["flushes"] for r in high),
                       host_contained_windows=len(contained),host_overlapping_high_guest_windows=len(overlaps),
                       host_high_write_windows=sum(h["high_write_latency"] for h in overlaps),
                       high_guest=high,overlapping_host=overlaps)
    return dict(guest_samples=len(d["samples"]),guest_invalid=invalid,guest_completed=d["completed"],
                host_available=hostfile.exists(),host_valid_intervals=len(host),host_invalid=bad,arms=arms)

if __name__=="__main__":
    p=argparse.ArgumentParser(description=__doc__)
    p.add_argument("root",type=Path)
    a=p.parse_args()
    print(json.dumps(analyze(a.root),indent=2))
