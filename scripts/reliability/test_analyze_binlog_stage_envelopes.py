import importlib.util
from pathlib import Path
import unittest

spec=importlib.util.spec_from_file_location("envelopes",Path(__file__).with_name("analyze-binlog-stage-envelopes.py"))
m=importlib.util.module_from_spec(spec)
spec.loader.exec_module(m)

class EnvelopeTest(unittest.TestCase):
    def test_parent_and_clock_boundaries(self):
        ms=10**9
        def row(t,e,n,a,b,op,parent=1):
            return (t,e,n,a*ms,b*ms,parent,"STATEMENT",op)
        r=m.analyze([
            row(1,2,m.PREFIX+"LOCK_log",1,2,"lock"),
            row(1,3,m.REDO,3,5,"sync"),
            row(1,4,m.BINLOG,5,6,"write"),
            row(1,5,m.PREFIX+"LOCK_sync",7,8,"lock"),
            row(1,6,m.BINLOG,9,11,"sync"),
            row(1,7,m.PREFIX+"LOCK_commit",12,13,"lock"),
            row(2,2,m.REDO,9,10,"sync"),
            row(2,3,m.PREFIX+"LOCK_log",1,2,"lock"),
        ])
        self.assertEqual(r["phases"]["flush"]["wall"]["p99_ms"],5)
        self.assertEqual(r["phases"]["flush"]["tail_means_ms"]["redo_sync_ps"],2)
        self.assertEqual(r["phases"]["sync"]["tail_means_ms"]["binlog_sync_ps"],2)
        self.assertEqual(r["binlog_sync_overlaps_redo"]["count"],1)
        self.assertEqual(r["rejected_envelopes"]["flush"],1)

if __name__=="__main__":unittest.main()
