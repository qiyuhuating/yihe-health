import importlib.util
from pathlib import Path
import unittest
spec=importlib.util.spec_from_file_location("batches",Path(__file__).with_name("analyze-binlog-sync-batches.py"))
batches=importlib.util.module_from_spec(spec)
spec.loader.exec_module(batches)

class BatchTest(unittest.TestCase):
    def test_exact_and_overlap(self):
        bounds={"start":100,"end":160,"xids":[110,130,160]}
        ops=[(1,2,"write",30),(3,5,"sync",0),(4,6,"write",30),(7,8,"sync",0)]
        r=batches.reconcile(bounds,ops)
        self.assertEqual(r["ambiguous_intervals"],2)
        self.assertEqual(r["unambiguous_membership_count"],2)
        self.assertEqual(r["confirmed_final_frontier"],3)
        r=batches.reconcile(bounds,[(1,2,"write",30),(3,4,"sync",0),(5,6,"write",30),(7,8,"sync",0)])
        self.assertEqual(r["exact_interval_histogram"],{2:1,1:1})
    def test_exact_write_parent_membership(self):
        b={"start":100,"end":160,"xids":[110,130,160]}
        writes=[(1,2,10,(1,10,"STATEMENT")),(3,4,20,(1,10,"STATEMENT")),(5,6,30,(2,20,"STATEMENT"))]
        r=batches.write_parent_groups(b,writes,[[100,110],[110,130],[130,160]])
        self.assertEqual(r["assigned_xids"],3)
        self.assertEqual(r["histogram"],{2:1,1:1})
        r=batches.write_parent_groups({"start":100,"end":160,"xids":[110,160]},writes,[[100,110],[110,160]])
        self.assertEqual(r["unresolved_ranges"],[[110,160]])
    def test_unreconciled(self):
        with self.assertRaisesRegex(ValueError,"byte total"):
            batches.reconcile({"start":100,"end":120,"xids":[120]},[(1,2,"write",10),(3,4,"sync",0)])

if __name__=="__main__": unittest.main()
