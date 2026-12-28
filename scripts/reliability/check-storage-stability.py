#!/usr/bin/env python3
"""Fail-closed experiment eligibility, not a production availability gate.

Historical VHDMP telemetry cannot certify a current benchmark. The current
gate requires complete pre/post probes and repeated same-config workload.
All thresholds are explicit experimental policy, not MySQL or SSD guarantees.
"""
import argparse
import csv
import importlib.util
import json
import math
import re
from datetime import datetime, timezone
from pathlib import Path

def load_module(name, filename):
    spec=importlib.util.spec_from_file_location(name,Path(__file__).with_name(filename))
    mod=importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod

vhdmp=load_module("vhdmp","summarize-vhdmp-flush-history.py")
barriers=load_module("barriers","summarize-durable-barriers.py")

POLICY=dict(max_history_age_seconds=7200,min_history_count=512,
            max_probe_gap_seconds=10,probe_rounds=256,
            probe_p99_limit_ms=12,probe_max_warning_ms=64,
            max_aa_p99_ratio=1.5,max_aa_flush_mean_ratio=1.5,
            max_health_reject_fraction=.05,history_tail_warning_ms=256,
            historical_one_second_target_ppm=1)

def utc(s):
    d=datetime.fromisoformat(s.strip())
    if d.tzinfo is None:
        raise ValueError("timestamp missing offset")
    return d.timestamp()

def historical(path, benchmark_start, expected_path):
    rows=json.loads(path.read_text(encoding="utf-8-sig"))
    if any({f["name"]:f["value"] for f in e["fields"]}["VhdFile"].casefold()!=expected_path.casefold() for e in rows):
        raise ValueError("wrong VHD path")
    eligible=[r for r in vhdmp.summarize(rows) if utc(r["utc"])<=benchmark_start]
    if not eligible:
        return {"status":"unknown","reason":"no prior summary"}
    latest=max(eligible,key=lambda r:utc(r["utc"]))
    age=benchmark_start-utc(latest["utc"])
    if age>POLICY["max_history_age_seconds"] or latest["count"]<POLICY["min_history_count"]:
        return {"status":"unknown","age_seconds":age,"latest":latest,"reason":"stale or sparse prior summary"}
    count=sum(r["count"] for r in eligible)
    tail_rates={f"{ms}ms":dict(count=sum(r[f"over_{ms}ms"] for r in eligible),
                               ppm=sum(r[f"over_{ms}ms"] for r in eligible)/count*1e6)
                for ms in (16,64,128,256,512,1000)}
    return {"status":"warning" if latest["over_256ms"] or tail_rates["1000ms"]["ppm"]>POLICY["historical_one_second_target_ppm"] else "observed",
            "age_seconds":age,"latest":latest,
            "reported_summary_count":len(eligible),"reported_flush_count":count,"tail_rates":tail_rates}

def inspect_probe(path, edge, pre):
    d=json.loads(path.read_text())
    if d["mode"]!="serial" or d["warm"] is not True or d["rounds"]!=POLICY["probe_rounds"] or d["bytes_written"]!=256*(8192+32768):
        raise ValueError("unexpected probe workload")
    start,end=d["start_unix_ns"]/1e9,d["end_unix_ns"]/1e9
    gap=edge-end if pre else start-edge
    if not start<end or not 0<=gap<=POLICY["max_probe_gap_seconds"]:
        raise ValueError("probe not adjacent to benchmark")
    if set(d["files"])!={"redo","binlog"}:
        raise ValueError("missing lanes")
    metrics={k:v["sync"] for k,v in d["files"].items()}
    for m in metrics.values():
        if m["count"]!=POLICY["probe_rounds"] or not 0<m["p50_ms"]<=m["p99_ms"]<=m["max_ms"]:
            raise ValueError("invalid probe distribution")
    ok=all(m["p99_ms"]<=POLICY["probe_p99_limit_ms"] for m in metrics.values())
    extreme=any(m["max_ms"]>POLICY["probe_max_warning_ms"] for m in metrics.values())
    return dict(pass_probe=ok,extreme_tail_warning=extreme,gap_seconds=gap,metrics=metrics)

def post_history(path, prior_path, start, end, expected_path):
    prior=json.loads(prior_path.read_text(encoding="utf-8-sig"))
    rows=json.loads(path.read_text(encoding="utf-8-sig"))
    old={e["record"] for e in prior}
    if any({f["name"]:f["value"] for f in e["fields"]}["VhdFile"].casefold()!=expected_path.casefold() for e in rows):
        raise ValueError("wrong post VHD path")
    relevant=[]
    for r in vhdmp.summarize(rows):
        if r["record"] in old:continue
        stamp=utc(r["utc"])
        seconds=int(r["interval"].split()[0])
        if stamp>=start and stamp-seconds<=end:relevant.append(r)
    return {"new_overlapping_summaries":relevant,
            "status":"warning" if any(r["over_256ms"] for r in relevant) else ("observed" if relevant else "no_new_overlapping_summary")}

def host_context(path, arms):
    # Host writes are not per-request Flush timings. Retain counter wraps/
    # resets as invalid intervals rather than assuming a counter width.
    with path.open(encoding="utf-8-sig") as f:
        rows=list(csv.DictReader(f))
    valid,invalid=[],[]
    for a,b in zip(rows,rows[1:]):
        f=int(b["frequency"])
        dt=(int(b["ticks"])-int(a["ticks"]))/f if f>0 else 0
        count=int(b["write_count"])-int(a["write_count"])
        ticks=int(b["write_ticks"])-int(a["write_ticks"])
        end=utc(b["utc"])
        if min(count,ticks)<0 or dt<=0 or int(a["frequency"])!=f:
            invalid.append(dict(utc=b["utc"],seconds=dt,write_count_delta=count,write_ticks_delta=ticks))
            continue
        valid.append((end-dt,end,count,ticks/f*1000,int(b["queue"])))
    by_arm={}
    for arm in arms:
        r=[x for x in valid if arm["start"]<=x[0] and x[1]<=arm["end"]]
        n=sum(x[2] for x in r)
        by_arm[arm["name"]]=dict(intervals=len(r),covered_seconds=sum(x[1]-x[0] for x in r),
                                 write_mean_ms=sum(x[3] for x in r)/n if n else None,
                                 max_sampled_queue=max((x[4] for x in r),default=None))
    return dict(samples=len(rows),invalid_intervals=invalid,arms=by_arm)

def evaluate(root, expected_path):
    arms=[]
    reasons=[]
    integrity_reasons=[]
    for name in ("A1","A2","A3","A4"):
        f=root/f"{name}.log"
        start,end=utc(f.with_suffix(".start").read_text()),utc(f.with_suffix(".end").read_text())
        if start>=end or (arms and start<=arms[-1]["end"]):
            raise ValueError("invalid arm ordering")
        s=f.read_text()
        if "\nPASS\n" not in s:
            raise ValueError("incomplete test "+name)
        counts=re.findall(r"FIXED offered=(\d+) completed=(\d+) rejected=(\d+) queue_dropped=(\d+) sos_offered=(\d+) sos_dropped=(\d+)",s)
        if len(counts)!=1:
            raise ValueError("missing or repeated accounting")
        offered,accepted,rejected,dropped,sos,sos_drop=map(int,counts[0])
        if offered!=960 or sos!=200 or accepted+rejected+dropped!=offered:
            raise ValueError("workload changed")
        physical=[json.loads(l.split("MIXED_PHYSICAL_WRITE ",1)[1]) for l in s.splitlines() if "MIXED_PHYSICAL_WRITE " in l]
        responses=[json.loads(l.split("MIXED_SOS_AB ",1)[1]) for l in s.splitlines() if "MIXED_SOS_AB " in l]
        if len(physical)!=1 or len(responses)!=1:
            raise ValueError("missing metrics")
        h=sorted((int(k),v) for k,v in physical[0]["traffic"]["schema_commit_histogram_ps_upper"].items())
        n=sum(v for _,v in h)
        if n<=0:raise ValueError("empty histogram")
        count=0
        for upper,v in h:
            count+=v
            if count*100>=n*99:
                p99=upper/1e9
                break
        d=responses[0]
        if d["health_count"]!=accepted or d["sos_count"]!=sos-sos_drop:
            raise ValueError("response accounting mismatch")
        before=inspect_probe(root/f"{name}-pre.json",start,True)
        after=inspect_probe(root/f"{name}-post.json",end,False)
        disk=barriers.disk_delta(f.with_suffix(".disk-before"),f.with_suffix(".disk-after"))
        if not disk["disk_flushes"] or not disk["disk_flush_mean_ms"]:
            raise ValueError("missing flush evidence")
        if not before["pass_probe"] or not after["pass_probe"]:reasons.append(name+": probe tail exceeds limit")
        if dropped or sos_drop:integrity_reasons.append(name+": queue drop")
        if rejected/offered>POLICY["max_health_reject_fraction"]:integrity_reasons.append(name+": health reject fraction exceeds limit")
        arms.append(dict(name=name,start=start,end=end,commit_p99_upper_ms=p99,health=accepted,
                         rejected=rejected,health_queue_drops=dropped,sos=d["sos_count"],sos_p99_ms=d["sos"]["p99_ms"],
                         pre=before,post=after,**disk))
    ratios={}
    for metric,limit in (("commit_p99_upper_ms",POLICY["max_aa_p99_ratio"]),("disk_flush_mean_ms",POLICY["max_aa_flush_mean_ratio"])):
        vals=[a[metric] for a in arms]
        ratio=max(vals)/min(vals)
        ratios[metric]=ratio
        if ratio>limit:reasons.append(metric+": A/A ratio exceeds limit")
    history=historical(root/"vhdmp-pre.json",arms[0]["start"],expected_path)
    if history["status"]=="unknown":reasons.append("missing fresh historical evidence")
    post=post_history(root/"vhdmp-post.json",root/"vhdmp-pre.json",arms[0]["start"],arms[-1]["end"],expected_path)
    return dict(eligible=not reasons and not integrity_reasons,reasons=reasons+integrity_reasons,workload_integrity_pass=not integrity_reasons,comparison_eligible=not reasons and not integrity_reasons,integrity_reasons=integrity_reasons,policy=POLICY,history=history,post_history=post,ratios=ratios,arms=arms,host_context=host_context(root/"host.csv",arms) if (root/"host.csv").exists() else None)

# Native Windows lacks the guest block-device counters used above. Treat
# observed MySQL sync tails as a separate stability guard, not disk latency.
NATIVE_POLICY = dict(
    probe_rounds=POLICY["probe_rounds"],
    probe_p99_limit_ms=POLICY["probe_p99_limit_ms"],
    probe_max_limit_ms=POLICY["probe_max_warning_ms"],
    max_aa_ratio=POLICY["max_aa_p99_ratio"],
    max_health_reject_fraction=POLICY["max_health_reject_fraction"],
    sos_p99_limit_ms=50,
)


def native_probe(path):
    row=json.loads(path.read_text(encoding="utf-8-sig"))
    values=sorted(row["samples_ms"])
    if len(values)!=NATIVE_POLICY["probe_rounds"] or row["count"]!=len(values) or any(not math.isfinite(v) or v<=0 for v in values):
        raise ValueError("invalid native probe samples")
    p99=values[(99*len(values)+99)//100-1]
    if not math.isclose(p99,row["p99_ms"],rel_tol=1e-9) or not math.isclose(values[-1],row["max_ms"],rel_tol=1e-9):
        raise ValueError("native probe summary mismatch")
    return dict(p99_ms=p99,max_ms=values[-1])


def native_stability(arms):
    if [a["name"] for a in arms]!=["A1","A2","A3","A4"]:
        raise ValueError("require four ordered native A/A arms")
    reasons=[]
    metrics=("commit_p99_ms","redo_sync_p99_ms","binlog_sync_p99_ms")
    ratios={}
    for k in metrics:
        vals=[a[k] for a in arms]
        if any(not math.isfinite(v) or v<=0 for v in vals):
            raise ValueError("invalid native P99")
        ratios[k]=max(vals)/min(vals)
        if ratios[k]>NATIVE_POLICY["max_aa_ratio"]:
            reasons.append(k+": A/A ratio exceeds limit")
    for a in arms:
        if a["health_queue_drops"] or a["sos_queue_drops"]:
            reasons.append(a["name"]+": queue drop")
        if a["rejected"]/960>NATIVE_POLICY["max_health_reject_fraction"]:
            reasons.append(a["name"]+": health reject fraction exceeds limit")
        if not 0<a["sos_p99_ms"]<=NATIVE_POLICY["sos_p99_limit_ms"]:
            reasons.append(a["name"]+": SOS P99 exceeds limit")
        for side in ("pre","post"):
            v=a[side]
            if v["p99_ms"]>NATIVE_POLICY["probe_p99_limit_ms"] or v["max_ms"]>NATIVE_POLICY["probe_max_limit_ms"]:
                reasons.append(a["name"]+": "+side+" probe tail exceeds limit")
    # These checks can reject unstable native evidence. Passing is only a
    # necessary condition: caller must still verify identical settings,
    # probe adjacency, host isolation and the actual candidate comparison.
    return dict(stability_checks_pass=not reasons,reasons=reasons,ratios=ratios,
                policy=NATIVE_POLICY,arms=arms,
                comparison_eligible=False,
                eligibility_note="Native screening only: independent probe adjacency and identical server settings require separate verification; no automatic promotion.")


def evaluate_native(root):
    trace=load_module("native_trace","analyze-ps-file-trace.py")
    arms=[]
    for name in ("A1","A2","A3","A4"):
        log=(root/f"arm-{name}.log").read_text(encoding="utf-8-sig")
        if "--- PASS: TestMixedSOSLatencyAB" not in log:
            raise ValueError("incomplete native test "+name)
        counts=re.findall(r"FIXED offered=(\d+) completed=(\d+) rejected=(\d+) queue_dropped=(\d+) sos_offered=(\d+) sos_dropped=(\d+)",log)
        coverage=re.findall(r"MIXED_PS_TRACE wait_history=(\d+)/(\d+) statement_history=(\d+)/(\d+)",log)
        responses=[json.loads(l.split("MIXED_SOS_AB ",1)[1]) for l in log.splitlines() if "MIXED_SOS_AB {" in l]
        if len(counts)!=1 or len(coverage)!=1 or len(responses)!=1:
            raise ValueError("missing or repeated native evidence")
        offered,accepted,rejected,dropped,sos,sos_drop=map(int,counts[0])
        wc,wl,sc,sl=map(int,coverage[0])
        d=responses[0]
        if offered!=960 or sos!=200 or accepted+rejected+dropped!=offered or d["variant"]!=name or d["health_count"]!=accepted or d["sos_count"]!=sos-sos_drop:
            raise ValueError("native workload accounting mismatch")
        if not 0<wc<wl or not 0<sc<sl:
            raise ValueError("native trace coverage unavailable")
        with (root/f"trace-{name}.jsonl").open(encoding="utf-8") as f:
            r=trace.analyze(json.loads(l) for l in f)
        parents=r["native_commit_parent_attribution"]
        if not parents or parents["commits_with_matched_waits"]!=r["commit"]["count"]:
            raise ValueError("native commit parent coverage incomplete")
        arms.append(dict(name=name,commit_p99_ms=r["commit"]["p99_ms"],
                         redo_sync_p99_ms=r["files"]["redo.sync"]["p99_ms"],
                         binlog_sync_p99_ms=r["files"]["binlog.sync"]["p99_ms"],
                         health=accepted,rejected=rejected,health_queue_drops=dropped,
                         sos=d["sos_count"],sos_queue_drops=sos_drop,sos_p99_ms=d["sos"]["p99_ms"],
                         pre=native_probe(root/f"probe-{name}-pre.json"),
                         post=native_probe(root/f"probe-{name}-post.json")))
    return native_stability(arms)


if __name__=="__main__":
    p=argparse.ArgumentParser(description=__doc__)
    p.add_argument("root",type=Path)
    modes=p.add_mutually_exclusive_group(required=True)
    modes.add_argument("--vhd-path")
    modes.add_argument("--native",action="store_true",help="screen native A/A evidence; not full comparison eligibility")
    p.add_argument("--require-pass",action="store_true")
    a=p.parse_args()
    result=evaluate_native(a.root) if a.native else evaluate(a.root,a.vhd_path)
    print(json.dumps(result,indent=2))
    if a.require_pass and not result["stability_checks_pass" if a.native else "comparison_eligible"]:raise SystemExit(2)
