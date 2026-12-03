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
        self.assertIsNone(stage['tail_same_thread_file_overlap_ms'])
        self.assertIsNone(result['tail_log_union_ms'])
        self.assertIsNone(result['tail_page_union_ms'])
        self.assertIsNone(result['tail_page_log_concurrent_ms'])
        self.assertIsNone(result['tail_same_thread_overlap_ms'])
        self.assertIsNone(result['native_commit_parent_attribution'])
        self.assertEqual(result['log_sync_by_page_active_at_start']['binlog.sync']['active']['count'],1)
        self.assertEqual(result['log_sync_by_page_active_at_start']['redo.sync']['inactive']['count'],1)

    def test_parent_identity_and_background_overlap(self):
        def event(kind,event,op,a,b,thread,id,parent=0,ptype="",ttype=""):
            return dict(kind=kind,event=event,operation=op,start_ps=a*10**9,end_ps=b*10**9,
                        thread=thread,event_id=id,parent_id=parent,parent_type=ptype,thread_type=ttype)
        # Statement clock deliberately far from the wait clock.
        records = [
            event("commit","statement/sql/commit","",1000,1020,1,10),
            event("wait","wait/synch/mutex/sql/MYSQL_BIN_LOG::LOCK_sync","lock",5,12,1,11,10,"STATEMENT"),
            event("file","wait/io/file/sql/binlog","sync",7,11,1,12,11,"WAIT","FOREGROUND"),
            event("file","wait/io/file/innodb/innodb_log_file","sync",9,14,2,10,0,"","BACKGROUND"),
            event("file","wait/io/file/innodb/innodb_data_file","write",8,10,3,10,0,"","BACKGROUND"),
            event("file","wait/io/file/innodb/innodb_data_file","write",11,16,4,10,0,"","FOREGROUND"),
        ]
        result = mod.analyze(records)
        matched = result["native_commit_parent_attribution"]
        self.assertEqual(matched["matched_waits"],2)
        self.assertEqual(matched["tail_wall_mean_ms"],20)
        self.assertEqual(matched["tail_observed_wait_union_mean_ms"],7)
        self.assertEqual(matched["tail_coordination_background_redo_overlap_mean_ms"],3)
        self.assertEqual(matched["tail_coordination_binlog_sync_overlap_mean_ms"],4)
        self.assertEqual(matched["tail_coordination_background_page_overlap_mean_ms"],2)
        longest = matched["longest_background_redo_sync"]
        self.assertEqual(longest["duration_ms"],5)
        self.assertEqual(longest["observed_background_page_overlap_ms"],1)
        self.assertEqual(longest["overlapping_coordination_commit_durations"]["count"],1)
        self.assertEqual(matched["tail_observed_log_sync_union_mean_ms"],4)
        self.assertEqual(matched["tail_matched_log_sync_background_overlap_mean_ms"],2)
        self.assertEqual(result["background_page_io_log_sync"]["binlog.sync"]["overlap_total_ms"],2)
        self.assertEqual(result["background_page_io_log_sync"]["redo.sync"]["overlap_total_ms"],1)
        self.assertIsNone(result["tail_log_union_ms"])

    def test_missing_events_rejected(self):
        with self.assertRaisesRegex(ValueError,'missing commit or log sync'):
            mod.analyze([])

if __name__=='__main__': unittest.main()
