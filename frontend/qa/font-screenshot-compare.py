"""Compare settled A/B screenshots and measure ordinary A/A capture noise."""
import json
from pathlib import Path
from PIL import Image, ImageChops

ROOT = Path(__file__).resolve().parent / 'artifacts/screenshots'

def compare(a, b):
    with Image.open(a) as first, Image.open(b) as second:
        assert first.size == second.size
        diff = ImageChops.difference(first.convert('RGB'), second.convert('RGB'))
        channels = diff.histogram()
        pixels = first.width * first.height
        rmse = (sum((i % 256)**2 * n for i,n in enumerate(channels))/(3*pixels))**0.5
        changed = ImageChops.lighter(ImageChops.lighter(*diff.split()[:2]),diff.split()[2])
        changed_pixels = pixels - changed.histogram()[0]
        return {'rmse_0_to_255':round(rmse,6),'changed_pixels':changed_pixels,'pixels':pixels,'max_channel_delta':max(hi for _,hi in diff.getextrema())}

results=[]
for route in ('overview','devices','notices'):
    for width in (1440,390):
        prefix=ROOT/f'font-{route}-{width}'
        paths=[Path(f'{prefix}-{arm}.png') for arm in ('A','B','A2')]
        results.append({'route':route,'width':width,'aa':compare(paths[0],paths[2]),'ab':compare(paths[0],paths[1])})
print(json.dumps(results,indent=2))
(ROOT.parent/'font-screenshot-comparison.json').write_text(json.dumps(results,indent=2)+'\n',encoding='utf-8')
if any(row['aa']['changed_pixels'] or row['ab']['changed_pixels'] for row in results):
    raise SystemExit('Screenshot pixel equality failed; inspect captures before approving')
