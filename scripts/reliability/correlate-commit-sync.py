#!/usr/bin/env python3
"""Correlate guest-observed sync syscalls with fixture COMMIT intervals."""
import argparse
from collections import defaultdict
from decimal import Decimal
import json
from pathlib import Path
import re

SYNC = re.compile(
    r"^(\d+\.\d+)\s+(fsync|fdatasync)\(\d+<(.+)>\)"
    r"\s+=\s+(-?\d+)(?:\s+[^<]+)?\s+<(\d+\.\d+)>\s*$"
)
KINDS = ("redo", "binlog", "doublewrite", "data", "undo", "other")


def ns(value):
    return int(Decimal(value) * 1_000_000_000)


def classify(path, binlog_prefix):
    parts = Path(path).parts
    name = Path(path).name
    if "#innodb_redo" in parts or re.fullmatch(r"ib_logfile\d+", name):
        return "redo"
    if re.fullmatch(re.escape(binlog_prefix) + r"\.\d+", name):
        return "binlog"
    if name.endswith(".dblwr"):
        return "doublewrite"
    if name.endswith(".ibd") or re.fullmatch(r"ibdata\d+", name):
        return "data"
    if re.fullmatch(r"undo[_]?\d+", name):
        return "undo"
    return "other"


def read_sync(paths, binlog_prefix):
    events = defaultdict(list)
    failed = 0
    for path in paths:
        for line in path.read_text(errors="strict").splitlines():
            if not re.search(r"\b(?:fdatasync|fsync)\(", line) and not re.search(
                r"<\.\.\. (?:fdatasync|fsync) resumed>", line
            ):
                continue
            m = SYNC.fullmatch(line)
            if not m:
                raise ValueError(f"unparsed sync event in {path}: {line}")
            stamp, _, filename, result, duration = m.groups()
            if int(result) != 0:
                failed += 1
                continue
            start = ns(stamp)
            end = start + ns(duration)
            events[classify(filename, binlog_prefix)].append((start, end))
    return events, failed


def union(intervals):
    merged = []
    for start, end in sorted(intervals):
        if end <= start:
            continue
        if merged and start <= merged[-1][1]:
            merged[-1] = (merged[-1][0], max(end, merged[-1][1]))
        else:
            merged.append((start, end))
    return merged


def overlap(intervals, start, end):
    return sum(max(0, min(b, end) - max(a, start)) for a, b in intervals
               if a < end and b > start)


def intersection(left, right):
    result = []
    i = j = 0
    while i < len(left) and j < len(right):
        a, b = left[i]
        c, d = right[j]
        start, end = max(a, c), min(b, d)
        if start < end:
            result.append((start, end))
        if b < d:
            i += 1
        else:
            j += 1
    return result


def percentile(values, p):
    values = sorted(values)
    return values[(len(values) * p + 99) // 100 - 1]


def read_spans(log):
    marker = "MIXED_COMMIT_SPANS "
    lines = [line.split(marker, 1)[1] for line in log.splitlines() if marker in line]
    if len(lines) != 1:
        raise ValueError("expected exactly one fixture COMMIT span record")
    spans = json.loads(lines[0])
    if not spans or any(
        s["lane"] not in ("health", "sos", "login")
        or type(s["start_ns"]) is not int or type(s["end_ns"]) is not int
        or not 0 < s["start_ns"] < s["end_ns"] for s in spans
    ):
        raise ValueError("invalid COMMIT spans")
    return spans


def correlate(spans, events):
    first = min(s["start_ns"] for s in spans)
    last = max(s["end_ns"] for s in spans)
    clipped = {
        k: [(max(a, first), min(b, last)) for a, b in events.get(k, [])
            if a < last and b > first] for k in KINDS
    }
    merged = {k: union(v) for k, v in clipped.items()}
    merged["any_sync"] = union([i for v in clipped.values() for i in v])
    merged["log_and_page_sync"] = intersection(
        union(clipped["redo"] + clipped["binlog"]),
        union(clipped["doublewrite"] + clipped["data"]),
    )
    if not any(clipped.values()):
        raise ValueError("no sync events overlap the fixture time range")
    durations = {
        k: [b - a for a, b in events.get(k, []) if first <= a < b <= last]
        for k in KINDS
    }
    result = {
        "sync_events_in_range": {k: len(v) for k, v in clipped.items()},
        "complete_sync_latency_ms": {
            k: {"count": len(v), "p50": percentile(v, 50) / 1e6,
                "p99": percentile(v, 99) / 1e6, "max": max(v) / 1e6}
            for k, v in durations.items() if v
        },
        "lanes": {},
    }
    for lane in sorted({s["lane"] for s in spans}):
        group = [(s["start_ns"], s["end_ns"]) for s in spans if s["lane"] == lane]
        p99 = percentile([b - a for a, b in group], 99)
        lane_out = {"count": len(group), "commit_p99_ms": p99 / 1e6}
        for label, selected in (
            ("all", group), ("tail", [(a, b) for a, b in group if b - a >= p99])
        ):
            lane_out[label] = {
                "count": len(selected),
                "overlap": {
                    k: {
                        "commits_with_overlap": sum(v > 0 for v in durations),
                        "mean_overlap_ms": sum(durations) / len(selected) / 1e6,
                        "max_overlap_ms": max(durations) / 1e6,
                    }
                    for k, iv in merged.items()
                    for durations in [[overlap(iv, a, b) for a, b in selected]]
                },
            }
        result["lanes"][lane] = lane_out
    return result


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--fixture-log", type=Path, required=True)
    parser.add_argument("--binlog-prefix", default="binlog")
    parser.add_argument("trace", type=Path, nargs="+")
    args = parser.parse_args()
    spans = read_spans(args.fixture_log.read_text())
    events, failed = read_sync(args.trace, args.binlog_prefix)
    if failed:
        raise ValueError(f"{failed} failed sync calls; reject trial")
    print(json.dumps(correlate(spans, events), indent=2))


if __name__ == "__main__":
    main()
