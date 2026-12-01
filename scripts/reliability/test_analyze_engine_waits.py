import importlib.util
import json
from pathlib import Path
from tempfile import TemporaryDirectory
import unittest

spec = importlib.util.spec_from_file_location("engine", Path(__file__).with_name("analyze-engine-waits.py"))
engine = importlib.util.module_from_spec(spec)
spec.loader.exec_module(engine)


class EngineTraceTest(unittest.TestCase):
    def test_nested_wait_union_and_thread_identity(self):
        with TemporaryDirectory() as tmp:
            root = Path(tmp)
            def write(name,rows):
                (root/name).write_text("".join("\t".join(map(str,r))+"\n" for r in rows))
            ms=10**9
            write("statements.tsv",[
                (1,1,"statement/sql/begin",1*ms,2*ms,0,0,0),
                (1,2,"statement/com/Execute",3*ms,13*ms,64,3*ms,0),
                (1,5,"statement/com/Execute",14*ms,24*ms,64,2*ms,0),
                (1,6,"statement/sql/commit",25*ms,35*ms,0,1*ms,0),
            ])
            write("waits-full.tsv",[
                (1,3,"wait/synch/mutex/innodb/a",104*ms,109*ms,2,"STATEMENT","lock"),
                (1,4,"wait/io/file/innodb/innodb_log_file",106*ms,110*ms,3,"WAIT","sync"),
                (2,1,"wait/synch/mutex/innodb/a",104*ms,112*ms,0,"","lock"),
            ])
            write("file-targets.tsv",[(1,4,3,"WAIT","sync","health_sample.ibd",0,4*ms)])
            write("threads.tsv",[(1,"thread/sql/one_connection","wait/synch/mutex/innodb/a",1,5*ms,5*ms)])
            thread=dict(thread=1,tid=11,start_ticks="10",name="thread/sql/one_connection",
                        run_ns=100,runnable_ns=20,slices=2)
            (root/"meta.json").write_text(json.dumps(dict(detailed=True,before=[thread],
                after=[dict(thread,run_ns=300,runnable_ns=50,slices=6)])))
            d=engine.analyze(root,64,1,1)
            u=d["statements"]["current_upsert"]
            self.assertEqual(u["tail_mean_sync_wait_ms"],5)
            self.assertEqual(u["tail_mean_file_wait_ms"],4)
            self.assertEqual(u["file_targets_tail"]["health_sample.ibd.sync"]["count"],1)
            self.assertEqual(u["tail_mean_combined_wait_ms"],6)
            self.assertEqual(u["tail_mean_direct_nested_wait_ms"],5)
            self.assertEqual(u["tail_mean_approx_unaccounted_ms"],1)
            self.assertEqual(d["scheduler"]["matched_workload_threads"],1)
            self.assertEqual(d["scheduler"]["workload_runnable_ms"],30/1e6)
            (root/"meta.json").write_text(json.dumps(dict(detailed=False,before=[],after=[])))
            self.assertIsNone(engine.analyze(root,64,1,1)["statements"]["current_upsert"]["tail_mean_sync_wait_ms"])

    def test_ambiguous_prepared_pair_rejected(self):
        with self.assertRaisesRegex(ValueError,"pair count"):
            engine.pairs.classify([],64,1,1)


if __name__=="__main__":
    unittest.main()
