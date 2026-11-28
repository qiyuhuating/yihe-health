#!/usr/bin/env python3
"""Count repeated InnoDB tablespace page writes in an isolated strace fixture.

Use -f -v -ttt -s 0 -yy with pwrite64,pwritev,pwritev2,io_submit.
The fixture drains outstanding writes before its end timestamp. AIO submissions
are not media completion events; reconcile byte totals with Performance Schema.
"""
import argparse
import collections
import json
import re
from pathlib import Path

LINE = re.compile(r'^(\d+)\s+(\d+)\.(\d{6})\s+(.*)$')
FILE = r'<([^>]+\.ibd)>'
PWRITE = re.compile(r'^pwrite64\(\d+' + FILE + r', .*?, (\d+), (\d+)\s*\)\s+=\s+(\d+)(?:\s|$)')
AIO = re.compile(r'\{[^{}]*aio_lio_opcode=IOCB_CMD_PWRITE, aio_fildes=\d+' + FILE + r', [^{}]*?aio_nbytes=(\d+), aio_offset=(\d+)[^{}]*\}')
RESULT = re.compile(r'\)\s+=\s+(\d+)(?:\s|$)')
TABLES = ('health_sample.ibd', 'health_change.ibd')


def completed_calls(path):
    pending = {}
    with path.open(encoding='utf-8', errors='replace') as f:
        for line in f:
            m = LINE.match(line)
            if not m:
                continue
            tid, seconds, micros, call = m.groups()
            stamp = int(seconds) * 1_000_000 + int(micros)
            if call.endswith('<unfinished ...>'):
                pending[tid] = (stamp, call.removesuffix('<unfinished ...>'))
                continue
            if call.startswith('<... '):
                prior = pending.pop(tid, None)
                if prior is None:
                    continue
                stamp, prefix = prior
                call = prefix + call.split(' resumed>', 1)[-1]
            yield stamp, call


def analyze(trace, windows):
    counts = [{k: collections.Counter() for k in TABLES} for _ in windows]
    totals = [{k: 0 for k in TABLES} for _ in windows]
    multi = [{k: 0 for k in TABLES} for _ in windows]
    unsupported = collections.Counter()
    for stamp, call in completed_calls(trace):
        for i, w in enumerate(windows):
            if not w['start_us'] <= stamp <= w['end_us']:
                continue
            if '/' + w['schema'] + '/' not in call or not any(k in call for k in TABLES):
                continue
            writes = []
            if call.startswith('pwrite64('):
                m = PWRITE.match(call)
                if m:
                    path, requested, offset, actual = m.groups()
                    if int(actual) > int(requested):
                        raise ValueError('invalid pwrite count')
                    writes.append((path, int(actual), int(offset)))
            elif call.startswith('io_submit('):
                accepted = RESULT.search(call)
                if accepted:
                    entries = re.findall(r'\{[^{}]*aio_lio_opcode=[^{}]*\}', call)
                    n = int(accepted[1])
                    if n > len(entries):
                        raise ValueError('AIO entries abbreviated')
                    for entry in entries[:n]:
                        m = AIO.fullmatch(entry)
                        if m:
                            path, length, offset = m.groups()
                            writes.append((path, int(length), int(offset)))
                        elif 'IOCB_CMD_PWRITE' in entry and any(k in entry for k in TABLES):
                            unsupported[(w['phase'], 'aio')] += 1
            if not writes and call.startswith(('pwrite64(', 'pwritev(', 'pwritev2(')):
                unsupported[(w['phase'], 'pwrite')] += 1
            for path, length, offset in writes:
                name = Path(path).name
                if Path(path).parent.name != w['schema'] or name not in TABLES or not length:
                    continue
                page = w['page_size']
                if offset % page or length % page:
                    raise ValueError(f'unaligned tablespace write: {path} {offset} {length}')
                totals[i][name] += length
                if length > page:
                    multi[i][name] += length // page
                counts[i][name].update(range(offset // page, (offset + length) // page))
    if unsupported:
        raise ValueError(f'unparsed writes: {unsupported}')
    result = []
    for i, w in enumerate(windows):
        tables = {}
        for name, pages in counts[i].items():
            writes = pages.total()
            distinct = len(pages)
            expected = w['table_bytes'].get(name, 0)
            tables[name] = dict(bytes=totals[i][name], ps_bytes=expected, delta_bytes=totals[i][name]-expected, page_writes=writes, distinct_pages=distinct, repeat_writes=writes-distinct, repeat_pct=100*(writes-distinct)/writes if writes else 0, max_writes_per_page=max(pages.values(), default=0), multi_page_write_pages=multi[i][name], hottest=pages.most_common(8))
        result.append(dict(phase=w['phase'], rows=w['rows'], page_size=w['page_size'], tables=tables))
    return result


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('trace', type=Path)
    parser.add_argument('fixture_log', type=Path)
    args = parser.parse_args()
    windows = [json.loads(line.split('PAGE_OFFSET_WINDOW ', 1)[1]) for line in args.fixture_log.read_text().splitlines() if 'PAGE_OFFSET_WINDOW ' in line]
    if not windows:
        raise SystemExit('No measured windows found')
    print(json.dumps(analyze(args.trace, windows), indent=2))


if __name__ == '__main__':
    main()
