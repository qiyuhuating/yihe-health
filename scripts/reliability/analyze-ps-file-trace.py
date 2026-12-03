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


def union_duration(intervals):
    return sum(b-a for a,b in merge(intervals))


def background_sync_overlap(groups, background_page):
    """Wait-clock-only intersection, not statement or physical disk time."""
    coverage = Coverage(background_page)
    result = {}
    for k in ("redo.sync", "binlog.sync"):
        hit, miss, overlap = [], [], []
        for a,b in groups[k]:
            duration = coverage.overlap(a,b)
            if duration:
                hit.append(b-a)
                overlap.append(duration)
            else:
                miss.append(b-a)
        result[k] = {
            "with_observed_background_page_io": stats(hit),
            "without_observed_background_page_io": stats(miss),
            "overlap_duration": stats(overlap),
            "overlap_total_ms": sum(overlap)/1e9,
        }
    return result


def parent_commit_attribution(commits, waits, background_page):
    """Match only exact native thread/event identities and captured WAIT parents."""
    if not commits or not all(r.get("event_id") for r in commits):
        return None
    identity = lambda r: (r["thread"], r["event_id"])
    commit_ids = {identity(r) for r in commits}
    wait_ids = {identity(r): r for r in waits if r.get("event_id")}
    if len(commit_ids) != len(commits) or len(wait_ids) != len(waits):
        raise ValueError("duplicate or missing native event identity")
    attached = defaultdict(list)
    unresolved = 0
    outside = 0
    for r in waits:
        parent = r
        visited = {identity(r)}
        while parent.get("parent_type") == "WAIT":
            key = (parent["thread"], parent.get("parent_id"))
            if key in visited:
                raise ValueError("cyclic native wait parent")
            visited.add(key)
            parent = wait_ids.get(key)
            if parent is None:
                break
        if parent is None or parent.get("parent_type") != "STATEMENT":
            unresolved += 1
            continue
        key = (parent["thread"], parent.get("parent_id"))
        if key in commit_ids:
            attached[key].append(r)
        else:
            outside += 1
    durations = sorted(r["end_ps"]-r["start_ps"] for r in commits)
    cutoff = durations[(len(durations)*99+99)//100-1]
    tail = [r for r in commits if r["end_ps"]-r["start_ps"] >= cutoff]
    by_name = defaultdict(list)
    all_union, file_union, sync_union, queue_union, overlap = [], [], [], [], []
    covered = 0
    background_page = merge(background_page)
    background_redo = [(w["start_ps"],w["end_ps"]) for w in waits
                       if w["kind"] == "file" and FILES[w["event"]] == "redo"
                       and w["operation"].lower() == "sync" and w.get("thread_type") == "BACKGROUND"]
    redo_sync = merge(background_redo)
    longest = None
    if background_redo:
        a,b = max(background_redo, key=lambda iv: iv[1]-iv[0])
        overlapping = [
            r["end_ps"]-r["start_ps"] for r in commits
            if any(w["kind"] == "wait" and max(a,w["start_ps"]) < min(b,w["end_ps"])
                   for w in attached.get(identity(r), ()))
        ]
        longest = {
            "duration_ms": (b-a)/1e9,
            "observed_background_page_overlap_ms": Coverage(background_page).overlap(a,b)/1e9,
            "overlapping_coordination_commit_durations": stats(overlapping),
        }
    binlog_sync = merge((w["start_ps"],w["end_ps"]) for w in waits
                        if w["kind"] == "file" and FILES[w["event"]] == "binlog"
                        and w["operation"].lower() == "sync")
    queue_redo, queue_binlog, queue_page = [], [], []
    for r in tail:
        rows = attached.get(identity(r), ())
        if rows:
            covered += 1
        files, log_syncs, queue, spans = [], [], [], []
        for w in rows:
            a,b = w["start_ps"],w["end_ps"]
            spans.append((a,b))
            name = w["event"]
            if w["kind"] == "file":
                name = FILES[name] + "." + w["operation"].lower()
                files.append((a,b))
                if name in ("redo.sync","binlog.sync"):
                    log_syncs.append((a,b))
            else:
                queue.append((a,b))
            by_name[name].append(b-a)
        all_union.append(union_duration(spans))
        file_union.append(union_duration(files))
        sync_union.append(union_duration(log_syncs))
        queue_spans = merge(queue)
        queue_union.append(union_duration(queue_spans))
        queue_redo.append(union_duration(intersection(queue_spans, redo_sync)))
        queue_binlog.append(union_duration(intersection(queue_spans, binlog_sync)))
        queue_page.append(union_duration(intersection(queue_spans, background_page)))
        overlap.append(union_duration(intersection(merge(log_syncs), background_page)))
    mean = lambda xs: sum(xs)/len(xs)/1e9
    return {
        "longest_background_redo_sync": longest,
        "matched_waits": sum(len(v) for v in attached.values()),
        "commits_with_matched_waits": len(attached),
        "unresolved_parent_waits": unresolved,
        "non_commit_or_uncaptured_statement_waits": outside,
        "tail_commits": len(tail),
        "tail_wall_mean_ms": mean([r["end_ps"]-r["start_ps"] for r in tail]),
        "tail_commits_with_matched_waits": covered,
        "tail_observed_wait_union_mean_ms": mean(all_union),
        "tail_observed_file_union_mean_ms": mean(file_union),
        "tail_observed_log_sync_union_mean_ms": mean(sync_union),
        "tail_observed_binlog_coordination_union_mean_ms": mean(queue_union),
        "tail_matched_log_sync_background_overlap_mean_ms": mean(overlap),
        "tail_coordination_background_redo_overlap_mean_ms": mean(queue_redo),
        "tail_coordination_binlog_sync_overlap_mean_ms": mean(queue_binlog),
        "tail_coordination_background_page_overlap_mean_ms": mean(queue_page),
        "tail_wait_events": {k: {**stats(v), "total_ms": sum(v)/1e9} for k,v in sorted(by_name.items())},
    }


def analyze(records):
    groups = defaultdict(list)
    commits = []
    statements = defaultdict(list)
    sizes = defaultdict(int)
    native_commits, native_waits, background_page = [], [], []
    thread_types = defaultdict(int)
    for r in records:
        a, b = r["start_ps"], r["end_ps"]
        if not 0 < a <= b:
            raise ValueError("invalid timer range")
        if r["kind"] == "commit":
            commits.append((a, b, r["thread"]))
            native_commits.append(r)
        elif r["kind"] in ("current_upsert", "history_insert"):
            statements[r["kind"]].append((a,b,r["thread"]))
        elif r["kind"] == "file":
            k = FILES[r["event"]] + "." + r["operation"].lower()
            if r["operation"].lower() not in ("sync", "write"):
                raise ValueError("unexpected operation")
            groups[k].append((a, b))
            native_waits.append(r)
            thread_types[r.get("thread_type") or "UNKNOWN"] += 1
            if k.startswith(("data.", "doublewrite.")) and r.get("thread_type") == "BACKGROUND":
                background_page.append((a,b))
            if r["operation"].lower() == "write":
                sizes[k] += r.get("bytes", 0)
        elif r["kind"] == "wait":
            native_waits.append(r)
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
    result["file_thread_type_counts"] = dict(thread_types)
    result["background_page_io_log_sync"] = (
        background_sync_overlap(groups, background_page)
        if thread_types.get("BACKGROUND") else None
    )
    result["native_commit_parent_attribution"] = parent_commit_attribution(
        native_commits, native_waits, background_page)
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
