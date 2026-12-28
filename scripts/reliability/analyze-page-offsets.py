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


def analyze(trace, windows, layouts=None):
    layouts = layouts or {}
    single = [{k: collections.Counter() for k in TABLES} for _ in windows]
    bulk = [{k: set() for k in TABLES} for _ in windows]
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
                page_ids = range(offset // page, (offset + length) // page)
                if length > page:
                    multi[i][name] += length // page
                    bulk[i][name].update(page_ids)
                else:
                    single[i][name].update(page_ids)
                counts[i][name].update(page_ids)
    if unsupported:
        raise ValueError(f'unparsed writes: {unsupported}')
    result = []
    for i, w in enumerate(windows):
        tables = {}
        for name in TABLES:
            pages = counts[i][name]
            writes = pages.total()
            distinct = len(pages)
            expected = w['table_bytes'].get(name, 0)
            tables[name] = dict(bytes=totals[i][name], ps_bytes=expected, delta_bytes=totals[i][name]-expected, page_writes=writes, distinct_pages=distinct, repeat_writes=writes-distinct, repeat_pct=100*(writes-distinct)/writes if writes else 0, max_writes_per_page=max(pages.values(), default=0), multi_page_write_pages=multi[i][name], hottest=pages.most_common(8))
            # Count only single-page writes to pages not covered by any
            # multi-page write in the measured window. This excludes bulk
            # initialization candidates, but cannot prove SQL causality.
            clean = {p: n for p, n in single[i][name].items() if p not in bulk[i][name]}
            tables[name]['single_only_pages'] = len(clean)
            tables[name]['single_only_writes'] = sum(clean.values())
            tables[name]['single_only_repeat_writes'] = sum(n-1 for n in clean.values())
            tables[name]['bytes_reconciled'] = totals[i][name] == expected
            partition = dict(bulk_touched=writes-distinct-tables[name]['single_only_repeat_writes'],
                             stable_index=0, end_only_index=0,
                             unresolved_single=tables[name]['single_only_repeat_writes'])
            tables[name]['repeat_partition'] = partition
            key = (w['schema'], w['phase'])
            endpoints = layouts.get(key, {})
            if 'before' in endpoints and 'after' in endpoints:
                old = endpoints['before'][name]
                new = endpoints['after'][name]
                groups = collections.defaultdict(lambda: dict(pages=0, writes=0, repeat_writes=0))
                end_groups = collections.defaultdict(lambda: dict(pages=0, writes=0, repeat_writes=0))
                growth = {p: n for p, n in pages.items() if p*w['page_size'] >= old['bytes']}
                tables[name]['growth_page_writes'] = sum(growth.values())
                tables[name]['growth_repeat_writes'] = sum(n-1 for n in growth.values())
                unknown = 0
                end_only = collections.defaultdict(lambda: dict(pages=0, writes=0, repeat_writes=0))
                partition['unresolved_single'] = 0
                for p, n in clean.items():
                    a = old['pages'].get(str(p))
                    b = new['pages'].get(str(p))
                    end_label = None
                    if b and b['type'] == 17855 and str(b['index']) in new['indexes']:
                        end_label = new['indexes'][str(b['index'])] + (':leaf' if b.get('level', 0) == 0 else ':internal')
                        g = end_groups[end_label]
                        g['pages'] += 1
                        g['writes'] += n
                        g['repeat_writes'] += n-1
                    stable = (
                        a and a == b and end_label is not None
                        and p*w['page_size'] < old['bytes']
                        and old['indexes'].get(str(a['index'])) == new['indexes'][str(a['index'])]
                    )
                    if stable:
                        g = groups[end_label]
                        partition['stable_index'] += n-1
                    else:
                        unknown += n
                        if end_label is None:
                            partition['unresolved_single'] += n-1
                            continue
                        g = end_only[end_label]
                        partition['end_only_index'] += n-1
                    g['pages'] += 1
                    g['writes'] += n
                    g['repeat_writes'] += n-1
                tables[name]['stable_index_pages'] = dict(groups)
                tables[name]['end_index_pages'] = dict(end_groups)
                tables[name]['unclassified_single_writes'] = unknown
                tables[name]['end_only_index_pages'] = dict(end_only)
            if sum(partition.values()) != writes-distinct:
                raise ValueError(f'repeat partition mismatch: {name}')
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
    layouts = {}
    for line in args.fixture_log.read_text().splitlines():
        if 'PAGE_LAYOUT ' in line:
            v = json.loads(line.split('PAGE_LAYOUT ', 1)[1])
            layouts.setdefault((v['schema'], v['phase']), {})[v['endpoint']] = v['tables']
    print(json.dumps(analyze(args.trace, windows, layouts), indent=2))


if __name__ == '__main__':
    main()
