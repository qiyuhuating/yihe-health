#!/usr/bin/env python3
"""Classify prepared DML in the specific all-new-version, 64-row solo fixture.

Export THREAD_ID,EVENT_ID,EVENT_NAME,TIMER_START,TIMER_END,ROWS_AFFECTED
in thread/event order; include all BEGIN/COMMIT/ROLLBACK and COM_STMT_EXECUTE
events with affected rows >= batch size. Refuse ambiguous/incomplete pairs.
Labels are inferred from the known two-statement fixture, not SQL text.
"""
import argparse
import csv
import json
from pathlib import Path


def classify(source, batch, expected, first_inserts):
    active = {}
    previous = {}
    commits = set()
    output = []
    first = 0
    for th, eid, name, start, end, affected in csv.reader(source, delimiter="\t"):
        th, eid, start, end, affected = map(int, (th, eid, start, end, affected))
        if eid <= previous.get(th, 0) or not 0 < start <= end:
            raise ValueError("invalid thread event order or timer")
        previous[th] = eid
        if name == "statement/sql/begin":
            if th in active:
                raise ValueError("nested BEGIN")
            active[th] = (end, [])
        elif name in ("statement/sql/commit", "statement/sql/rollback"):
            if th not in active:
                raise ValueError("missing BEGIN")
            opened, writes = active.pop(th)
            if name == "statement/sql/commit":
                commits.add((th, start, end))
            if not writes:
                continue
            if name != "statement/sql/commit" or len(writes) != 2:
                raise ValueError("not a committed two-write transaction")
            a, b = writes
            if not opened <= a[0] <= a[1] <= b[0] <= b[1] <= start:
                raise ValueError("overlapping or out-of-transaction writes")
            if a[2] not in (batch, 2 * batch) or b[2] != batch:
                raise ValueError("unexpected affected-row sequence")
            first += a[2] == batch
            for kind, (lo, hi, count) in zip(("current_upsert", "history_insert"), writes):
                output.append(dict(kind=kind, event="statement/com/Execute",
                                   thread=th, start_ps=lo, end_ps=hi, rows_affected=count))
        elif name == "statement/com/Execute":
            if th not in active or affected < batch:
                raise ValueError("unexpected candidate")
            active[th][1].append((start, end, affected))
        else:
            raise ValueError("unknown candidate")
    if active or len(output) != 2 * expected or first != first_inserts:
        raise ValueError(f"pair count/coverage mismatch: pairs={len(output)//2}, first={first}, active={len(active)}")
    return commits, output


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("candidates", type=Path)
    p.add_argument("trace", type=Path)
    p.add_argument("--batch", type=int, required=True)
    p.add_argument("--expected", type=int, required=True)
    p.add_argument("--first-inserts", type=int, required=True)
    args = p.parse_args()
    with args.candidates.open() as src:
        commits, events = classify(src, args.batch, args.expected, args.first_inserts)
    with args.trace.open() as trace:
        records = [json.loads(line) for line in trace]
    native_commits = {(r["thread"], r["start_ps"], r["end_ps"]) for r in records if r["kind"] == "commit"}
    if native_commits != commits or any(r["kind"] in ("current_upsert", "history_insert") for r in records):
        raise ValueError("native commit coverage mismatch or statement labels already present")
    for record in records + events:
        print(json.dumps(record, separators=(",", ":")))


if __name__ == "__main__":
    main()
