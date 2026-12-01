#!/usr/bin/env python3
"""Analyze captured durations. Never correlate statement and wait clocks."""
import argparse
from bisect import bisect_right
from collections import defaultdict
import json
from pathlib import Path

FILES = {
    "wait/io/file/innodb/innodb_log_file": "redo",
    "wait/io/file/sql/binlog": "binlog",
    "wait/io/file/innodb/innodb_data_file": "data",
    "wait/io/file/innodb/innodb_dblwr_file": "doublewrite",
}


def merge(intervals):
    result = []
    for a, b in sorted(intervals):
        if result and a <= result[-1][1]:
            result[-1] = result[-1][0], max(b, result[-1][1])
        else:
            result.append((a, b))
    return result


class Coverage:
    def __init__(self, intervals):
        self.intervals = merge(intervals)
        self.starts = [a for a, _ in self.intervals]
        self.ends = [b for _, b in self.intervals]

    def active(self, at):
        i = bisect_right(self.starts, at) - 1
        return i >= 0 and at < self.ends[i]

    def overlap(self, a, b):
        i = bisect_right(self.ends, a)
        total = 0
        while i < len(self.intervals) and self.starts[i] < b:
            x, y = self.intervals[i]
            total += min(b, y) - max(a, x)
            i += 1
        return total


def intersection(left, right):
    out = []
    i = j = 0
    while i < len(left) and j < len(right):
        a,b = left[i]
        c,d = right[j]
        if max(a,c) < min(b,d):
            out.append((max(a,c),min(b,d)))
        if b < d:
            i += 1
        else:
            j += 1
    return out


def stats(durations):
    if not durations:
        return {"count": 0}
    vals = sorted(durations)
    return {
        "count": len(vals),
        "p50_ms": vals[(len(vals)*50+99)//100-1]/1e9,
        "p99_ms": vals[(len(vals)*99+99)//100-1]/1e9,
        "max_ms": vals[-1]/1e9,
    }


def analyze(records):
    groups = defaultdict(list)
    commits = []
    statements = defaultdict(list)
    sizes = defaultdict(int)
    for r in records:
        a, b = r["start_ps"], r["end_ps"]
        if not 0 < a <= b:
            raise ValueError("invalid timer range")
        if r["kind"] == "commit":
            commits.append((a, b, r["thread"]))
        elif r["kind"] in ("current_upsert", "history_insert"):
            statements[r["kind"]].append((a,b,r["thread"]))
        elif r["kind"] == "file":
            k = FILES[r["event"]] + "." + r["operation"].lower()
            if r["operation"].lower() not in ("sync", "write"):
                raise ValueError("unexpected operation")
            groups[k].append((a, b))
            if r["operation"].lower() == "write":
                sizes[k] += r.get("bytes", 0)
        else:
            raise ValueError("unexpected event kind")
    if not commits or not groups["redo.sync"] or not groups["binlog.sync"]:
        raise ValueError("missing commit or log sync records")
    page = Coverage([iv for k, v in groups.items()
                     if k.startswith(("data.", "doublewrite.")) for iv in v])
    commit_stats = stats([b-a for a,b,_ in commits])
    tail_threshold = sorted(b-a for a,b,_ in commits)[(len(commits)*99+99)//100-1]
    tail = [(a,b,th) for a,b,th in commits if b-a >= tail_threshold]
    result = {
        "commit": commit_stats,
        "files": {k: {**stats([b-a for a,b in v]), "bytes":sizes[k]}
                  for k,v in sorted(groups.items())},
        "tail_count":len(tail),
        "cross_clock_attribution": "unavailable: statement and wait timer domains differ; use engine parent-event trace",
        "tail_overlap_ms": None,
        "tail_log_union_ms": None,
        "tail_page_union_ms": None,
        "tail_page_log_concurrent_ms": None,
        "tail_same_thread_overlap_ms": None,
        "log_sync_by_page_active_at_start": {},
    }
    for k in ("redo.sync","binlog.sync"):
        v = groups[k]
        result["log_sync_by_page_active_at_start"][k] = {
            "active": stats([b-a for a,b in v if page.active(a)]),
            "inactive": stats([b-a for a,b in v if not page.active(a)]),
        }
    # Statement-to-statement overlap uses the same clock; file attribution does not.
    stage_intervals = {**statements, "commit": commits}
    stage_coverage = {k: Coverage((a,b) for a,b,_ in v) for k,v in stage_intervals.items()}
    result["statement_stages"] = {}
    for stage, spans in stage_intervals.items():
        durations = sorted(b-a for a,b,_ in spans)
        cutoff = durations[(len(durations)*99+99)//100-1]
        slow = [(a,b,th) for a,b,th in spans if b-a >= cutoff]
        mean = lambda fn: sum(fn(a,b,th) for a,b,th in slow)/len(slow)/1e9
        result["statement_stages"][stage] = {
            **stats(durations), "tail_count": len(slow),
            "tail_mean_ms": mean(lambda a,b,th:b-a),
            "tail_log_sync_union_ms": None,
            "tail_page_io_union_ms": None,
            "tail_file_overlap_ms": None,
            "tail_same_thread_file_overlap_ms": None,
            "tail_other_stage_overlap_ms": {
                k: mean(lambda a,b,th,c=c:c.overlap(a,b))
                for k,c in stage_coverage.items() if k != stage
            },
        }
    return result


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("trace", type=Path)
    args = parser.parse_args()
    with args.trace.open() as f:
        print(json.dumps(analyze(json.loads(l) for l in f), indent=2))
