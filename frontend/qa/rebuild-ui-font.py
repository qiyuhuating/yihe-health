"""Repartition the shipped CJK webfont CSS using the same Adobe variable OTF."""
import argparse
import hashlib
import json
from pathlib import Path
import re
from fontTools import subset
from fontTools.ttLib import TTFont
from fontTools.pens.recordingPen import RecordingPen

ROOT = Path(__file__).resolve().parents[1]
CSS = ROOT / 'src/assets/css/fonts.css'
FONTS = ROOT / 'public/static/fonts/source-han-serif-sc'
PATTERN = re.compile(r'(@font-face\s*\{[^}]*?url\("/static/fonts/source-han-serif-sc/([^"?]+)(?:\?v=[0-9a-f]+)?"\)[^}]*?unicode-range:\s*)([^;]+)(;[^}]*\})')

def decode(value):
    result = set()
    for item in value.split(','):
        bounds = item.strip().removeprefix('U+').split('-')
        result.update(range(int(bounds[0],16),int(bounds[-1],16)+1))
    return result

def encode(points):
    runs = []
    for point in sorted(points):
        if runs and runs[-1][1] + 1 == point:
            runs[-1][1] = point
        else:
            runs.append([point,point])
    return ','.join(f'U+{a:X}' if a==b else f'U+{a:X}-{b:X}' for a,b in runs)

def axis(font):
    return [(a.axisTag,a.minValue,a.defaultValue,a.maxValue) for a in font['fvar'].axes]

def outline(font, cp, weight):
    glyph = font.getGlyphSet(location={'wght':weight})[font.getBestCmap()[cp]]
    pen = RecordingPen()
    glyph.draw(pen)
    return glyph.width, pen.value

def compatible(a,b):
    if abs(a[0]-b[0])>0.01 or len(a[1])!=len(b[1]):
        return False
    for (op1, args1), (op2,args2) in zip(a[1],b[1]):
        if op1!=op2 or len(args1)!=len(args2):
            return False
        for p,q in zip(args1,args2):
            if len(p)!=len(q) or any(abs(x-y)>0.01 for x,y in zip(p,q)):
                return False
    return True

def main():
    parser=argparse.ArgumentParser()
    parser.add_argument('source',type=Path)
    parser.add_argument('--apply',action='store_true')
    args=parser.parse_args()
    css=CSS.read_text(encoding='utf-8')
    matches=list(PATTERN.finditer(css))
    parts={m[2]:decode(m[3]) for m in matches}
    old_common=parts['ui-common.woff2']
    declared=set().union(*parts.values())
    assert sum(map(len,parts.values()))==len(declared), 'Overlapping CSS coverage'
    text=''.join(p.read_text(encoding='utf-8') for p in sorted((ROOT/'src').rglob('*')) if p.suffix in {'.vue','.ts','.css'} and p.name not in {'generated-api.d.ts','fonts.css'})
    hot=old_common|({ord(c) for c in text if ord(c)>=0x2e80}&declared)
    assert hashlib.sha256(args.source.read_bytes()).hexdigest() == '24980e3fdbdf7cbef800133c9bc8937cb65533ca50f0bd0565115db496f57220', 'Unexpected Adobe source digest'
    source=TTFont(args.source,recalcTimestamp=False)
    original=TTFont(FONTS/'ui-common.woff2')
    assert source['name'].getDebugName(5)==original['name'].getDebugName(5), 'Different upstream version'
    assert axis(source)==axis(original)
    assert hot<=set(source.getBestCmap())
    options=subset.Options()
    options.name_IDs=['*']
    options.name_languages=['*']
    options.name_legacy=True
    options.layout_features=['*']
    options.recalc_timestamp=False
    sub=subset.Subsetter(options=options)
    sub.populate(unicodes=hot)
    sub.subset(source)
    # Preserve the established subset family alias and Adobe licensing metadata.
    # Keep source name IDs used by variation/layout tables.
    names=source['name']
    for record in names.names:
        if record.nameID in {1,3,4,6,16,17,25}:
            matching=original['name'].getName(record.nameID,record.platformID,record.platEncID,record.langID)
            if matching is not None:
                record.string=matching.string
            else:
                value=record.toUnicode().replace('Source Han Serif SC','Care Han Serif SC').replace('SourceHanSerifSC','CareHanSerifSC').replace('Source Han Serif','Care Han Serif').replace('SourceHanSerif','CareHanSerif')
                record.string=value
    source.flavor='woff2'
    candidate=FONTS/'ui-common.candidate.woff2'
    source.save(candidate)
    try:
        new=TTFont(candidate)
        assert axis(new)==axis(original)
        assert hot<=set(new.getBestCmap())
        tested=0
        for name,points in parts.items():
            transferred=hot&points
            if not transferred:
                continue
            old=TTFont(FONTS/name)
            # Every promoted or retained codepoint, three weights. Compare outlines
            # and horizontal advance; screenshots cover actual browser shaping.
            for cp in sorted(transferred):
                for weight in (250,600,900):
                    assert compatible(outline(old,cp,weight),outline(new,cp,weight)), f'Outline or width changed: {name} U+{cp:X} wght={weight}'
                    tested+=1
        def replacement(match):
            name=match[2]
            points=hot if name=='ui-common.woff2' else parts[name]-hot
            return match[1]+encode(points)+match[4] if points else ''
        updated=PATTERN.sub(replacement,css)
        remaining=[decode(m[3]) for m in PATTERN.finditer(updated)]
        assert set().union(*remaining)==declared and sum(map(len,remaining))==len(declared)
        report={'upstream_version':source['name'].getDebugName(5),'upstream_sha256':hashlib.sha256(args.source.read_bytes()).hexdigest(),'old_common_codepoints':len(old_common),'new_common_codepoints':len(hot),'promoted_codepoints':len(hot-old_common),'old_common_bytes':(FONTS/'ui-common.woff2').stat().st_size,'new_common_bytes':candidate.stat().st_size,'outline_checks':tested,'css_coverage':len(declared),'declared_files':len(remaining),'weight_axis':axis(new)}
        print(json.dumps(report,indent=2))
        if args.apply:
            version=hashlib.sha256(candidate.read_bytes()).hexdigest()[:12]
            pattern=r'(?<=/source-han-serif-sc/)ui-common\.woff2(?:\?v=[0-9a-f]+)?'
            index=ROOT/'index.html'
            html=re.sub(pattern,'ui-common.woff2?v='+version,index.read_text(encoding='utf-8'))
            updated=re.sub(pattern,'ui-common.woff2?v='+version,updated)
            candidate.replace(FONTS/'ui-common.woff2')
            CSS.write_text(updated,encoding='utf-8',newline='\n')
            index.write_text(html,encoding='utf-8',newline='\n')
    finally:
        candidate.unlink(missing_ok=True)

if __name__=='__main__':
    main()
