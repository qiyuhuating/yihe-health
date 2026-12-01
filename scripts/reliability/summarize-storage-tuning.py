#!/usr/bin/env python3
"""Summarize fixed-arrival storage-tuning ABBA; compare per-run percentiles."""
import argparse
import json
import re
from pathlib import Path
from statistics import mean


def read_arm(path):
    data = {}
    for line in path.read_text().splitlines():
        if "MIXED_STORAGE_SETTINGS " in line:
            data["settings"] = dict(re.findall(r"(\w+)=(\w+)", line.split("MIXED_STORAGE_SETTINGS ", 1)[1]))
        if "MIXED_STORAGE_COUNTERS " in line:
            data["counters"] = {k: int(v) for k, v in re.findall(r"(\w+)=(\d+)", line.split("MIXED_STORAGE_COUNTERS ", 1)[1])}
        if "MIXED_GROUP groups=" in line:
            data["history"] = {k: int(v) for k, v in re.findall(r"(\w+)=(\d+)", line.split("MIXED_GROUP ", 1)[1])}
        if "FIXED offered=" in line:
            data["arrivals"] = {k: int(v) for k, v in re.findall(r"(\w+)=(\d+)", line.split("FIXED ", 1)[1].split(" changes=")[0])}
        if "MIXED_PHASES " in line:
            data["phases"] = json.loads(line.split("MIXED_PHASES ", 1)[1])
        if "MIXED_SOS_AB " in line:
            data["http"] = json.loads(line.split("MIXED_SOS_AB ", 1)[1])
        if "MIXED_PHYSICAL_WRITE " in line:
            physical = json.loads(line.split("MIXED_PHYSICAL_WRITE ", 1)[1])
            buckets = sorted((int(k), v) for k, v in physical["traffic"]["schema_commit_histogram_ps_upper"].items())
            total = sum(v for _, v in buckets)
            cumulative = 0
            if total <= 0:
                raise ValueError("empty commit histogram")
            for upper, count in buckets:
                cumulative += count
                if cumulative * 100 >= total * 99:
                    data["commit_p99_upper_ms"] = upper / 1e9
                    break
            data["file_bytes"] = {k.rsplit("/", 1)[-1]: v["write_bytes"] for k, v in physical["complete"]["file_operation_delta"].items()}
            data["table_bytes"] = physical["table_complete"]
        if "MIXED_EXTENT " in line:
            extent = dict(re.findall(r"(phase|table|size|allocated|extend)=(\w+)", line))
            data.setdefault("extent", {})[extent["phase"]+"_"+extent["table"]] = {k: int(extent[k]) for k in ("size", "allocated", "extend")}
    if "\nPASS\n" not in path.read_text():
        raise ValueError(f"incomplete run {path}")
    a, h, c = data["arrivals"], data["history"], data["counters"]
    if h["groups"] or a["offered"] != 960 or a["sos_offered"] != 200:
        raise ValueError("not the ordinary fixed-burst fixture")
    if h["durable_samples"] <= 0 or h["durable_samples"] != a["completed"] * 64 - h["duplicate_samples"]:
        raise ValueError("history mismatch")
    if c["cache_disk"] > c["cache_use"] or h["nonces"] != a["completed"] + a["sos_offered"] - a["sos_dropped"]:
        raise ValueError("cache/nonce mismatch")
    data["file_per_event"] = {k: v/h["durable_samples"] for k, v in data["file_bytes"].items()}
    data["table_per_event"] = {k: v/h["durable_samples"] for k, v in data["table_bytes"].items()}
    return data


def metrics(d):
    return {
        "commit_p99_upper_ms": d["commit_p99_upper_ms"],
        "health_p99_ms": d["http"]["health"]["p99_ms"],
        "sos_p99_ms": d["http"]["sos"]["p99_ms"],
        "samples_per_second": d["http"]["health_samples_per_second"],
        "health_success": d["arrivals"]["completed"],
        "sos_success": d["http"]["sos_count"],
        "cache_use": d["counters"]["cache_use"],
        "cache_disk": d["counters"]["cache_disk"],
        "binlog_misc": d["counters"]["binlog_misc"],
        "cache_disk_fraction": d["counters"]["cache_disk"]/d["counters"]["cache_use"],
        "upsert_p99_ms": d["phases"]["health.health_current_upsert"]["latency"]["p99_ms"],
        "history_insert_p99_ms": d["phases"]["health.health_history_insert"]["latency"]["p99_ms"],
        "lock_hold_p99_ms": d["phases"]["health.health_single_lock_hold"]["latency"]["p99_ms"],
        **{k+"_bytes_per_event": v for k, v in d["file_per_event"].items()},
    }


def summarize(root, prefix):
    arms = {arm: read_arm(root / f"{prefix}-{arm}.log") for arm in ("A1", "B1", "B2", "A2")}
    m = {k: metrics(v) for k, v in arms.items()}
    comparison = {}
    for k in m["A1"]:
        a = mean(m[arm][k] for arm in ("A1", "A2"))
        b = mean(m[arm][k] for arm in ("B1", "B2"))
        comparison[k] = {"baseline": a, "candidate": b, "change_percent": (b/a-1)*100 if a else None}
    return {"arms": arms, "metrics": m, "comparison": comparison}


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("root", type=Path)
    parser.add_argument("prefix")
    args = parser.parse_args()
    print(json.dumps(summarize(args.root,args.prefix),indent=2))
