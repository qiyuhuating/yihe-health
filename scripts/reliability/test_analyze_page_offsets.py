import importlib.util
from pathlib import Path
from tempfile import TemporaryDirectory
import unittest

spec = importlib.util.spec_from_file_location('page_offsets', Path(__file__).with_name('analyze-page-offsets.py'))
mod = importlib.util.module_from_spec(spec)
spec.loader.exec_module(mod)


class PageOffsetsTest(unittest.TestCase):
    def test_disjoint_repeat_attribution_and_missing_table(self):
        page = 16384
        name = 'health_sample.ibd'
        with TemporaryDirectory() as tmp:
            trace = Path(tmp) / 'trace'
            # Four pairs: stable leaf, changed index, unresolved, bulk-covered.
            offsets = [(0,1),(0,1),(1,1),(1,1),(2,1),(2,1),(3,2),(3,1)]
            trace.write_text('\n'.join(
                f'1 1.{i:06d} pwrite64(4</db/s/{name}>, "", {n*page}, {off*page}) = {n*page}'
                for i, (off,n) in enumerate(offsets)
            ), encoding='utf-8')
            a = dict(type=17855,index=1,level=0)
            b = dict(type=17855,index=2,level=0)
            before = dict(bytes=5*page,pages={'0':a,'1':a},indexes={'1':'PRIMARY','2':'secondary'})
            after = dict(bytes=5*page,pages={'0':a,'1':b},indexes=before['indexes'])
            empty = dict(bytes=0,pages={},indexes={})
            windows = [dict(start_us=1000000,end_us=2000000,schema='s',phase='p',rows=1,page_size=page,
                            table_bytes={name:9*page,'health_change.ibd':page})]
            layouts = {('s','p'):{'before':{name:before,'health_change.ibd':empty},
                                  'after':{name:after,'health_change.ibd':empty}}}
            tables = mod.analyze(trace, windows, layouts)[0]['tables']
            current = tables[name]
            self.assertTrue(current['bytes_reconciled'])
            self.assertEqual(current['repeat_partition'], dict(bulk_touched=1,stable_index=1,end_only_index=1,unresolved_single=1))
            self.assertEqual(current['end_only_index_pages']['secondary:leaf']['repeat_writes'],1)
            self.assertFalse(tables['health_change.ibd']['bytes_reconciled'])
            self.assertEqual(tables['health_change.ibd']['delta_bytes'],-page)

if __name__ == '__main__':
    unittest.main()
