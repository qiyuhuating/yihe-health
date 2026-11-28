import importlib.util
from pathlib import Path
import unittest

spec = importlib.util.spec_from_file_location('analyze',Path(__file__).with_name('analyze-ps-file-trace.py'))
mod = importlib.util.module_from_spec(spec)
spec.loader.exec_module(mod)

class NativeTraceTest(unittest.TestCase):
    def test_overlap_and_thread_identity(self):
        def event(kind,event,op,a,b,thread=1):
            return dict(kind=kind,event=event,operation=op,start_ps=a*10**9,end_ps=b*10**9,thread=thread)
        result=mod.analyze([
            event('commit','statement/sql/commit','',10,20),
            event('current_upsert','statement/sql/insert','',9,15,3),
            event('history_insert','statement/sql/insert','',14,17,4),
            event('file','wait/io/file/innodb/innodb_log_file','sync',11,15,2),
            event('file','wait/io/file/sql/binlog','sync',14,19),
            event('file','wait/io/file/innodb/innodb_dblwr_file','write',12,16,3),
            event('file','wait/io/file/innodb/innodb_data_file','sync',18,21,3),
        ])
        self.assertEqual(result['commit']['p99_ms'],10)
        stage=result['statement_stages']['current_upsert']
        self.assertEqual(stage['p99_ms'],6)
        self.assertEqual(stage['tail_other_stage_overlap_ms']['commit'],5)
        self.assertEqual(stage['tail_same_thread_file_overlap_ms']['doublewrite.write'],3)
        self.assertEqual(result['tail_log_union_ms'],8)
        self.assertEqual(result['tail_page_union_ms'],6)
        self.assertEqual(result['tail_page_log_concurrent_ms'],5)
        self.assertEqual(result['tail_same_thread_overlap_ms']['redo.sync'],0)
        self.assertEqual(result['tail_same_thread_overlap_ms']['binlog.sync'],5)
        self.assertEqual(result['log_sync_by_page_active_at_start']['binlog.sync']['active']['count'],1)
        self.assertEqual(result['log_sync_by_page_active_at_start']['redo.sync']['inactive']['count'],1)

    def test_missing_events_rejected(self):
        with self.assertRaisesRegex(ValueError,'missing commit or log sync'):
            mod.analyze([])

if __name__=='__main__': unittest.main()
