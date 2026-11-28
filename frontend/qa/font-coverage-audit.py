"""Audit source-code CJK characters against shipped font CSS ranges; no font modification."""
from collections import Counter
from pathlib import Path
import json
import re

root = Path(__file__).resolve().parents[1]
css = (root / 'src/assets/css/fonts.css').read_text(encoding='utf-8')
font_root = root / 'public/static/fonts/source-han-serif-sc'
parts = {}
for match in re.finditer(r'url\("/static/fonts/source-han-serif-sc/([^"?]+)(?:\?v=[0-9a-f]+)?"\)[^}]*unicode-range:\s*([^;]+)', css):
    name, ranges = match.groups()
    points = set()
    for value in ranges.split(','):
        bounds = value.strip().removeprefix('U+').split('-')
        start = int(bounds[0],16)
        end = int(bounds[-1],16)
        points.update(range(start,end+1))
    parts[name] = points
assert 'ui-common.woff2' in parts
common = parts['ui-common.woff2']
frequency = Counter()
for source in sorted((root/'src').rglob('*')):
    if source.suffix in {'.vue','.ts','.css'} and source.name not in {'generated-api.d.ts','fonts.css'}:
        frequency.update(ord(ch) for ch in source.read_text(encoding='utf-8') if 0x4e00 <= ord(ch) <= 0x9fff)
missing = sorted(set(frequency)-common)
covered = set().union(*parts.values())
needed = {name: sorted(set(missing)&points) for name,points in parts.items() if name!='ui-common.woff2' and set(missing)&points}
absent = [name for name in parts if not (font_root/name).is_file()]
print(json.dumps({
    'source_unique_basic_cjk':len(frequency),
    'source_unique_basic_cjk_outside_common':len(missing),
    'source_cjk_not_declared_in_css':len(set(frequency)-covered),
    'declared_pieces':len(parts),
    'missing_files':absent,
    'additional_pieces_for_source_characters':len(needed),
    'additional_shipped_bytes':sum((font_root/name).stat().st_size for name in needed if (font_root/name).is_file()),
    'most_frequent_noncommon_codepoints':[{'codepoint':f'U+{p:04X}','count':frequency[p]} for p in sorted(missing,key=lambda p:-frequency[p])[:20]]
},indent=2))
