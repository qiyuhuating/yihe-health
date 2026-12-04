import importlib.util
import json
import tempfile
import unittest
from pathlib import Path

spec=importlib.util.spec_from_file_location("gate",Path(__file__).with_name("check-storage-stability.py"))
gate=importlib.util.module_from_spec(spec)
spec.loader.exec_module(gate)

class GateTest(unittest.TestCase):
    def test_probe_tail_and_gap(self):
        with tempfile.TemporaryDirectory() as tmp:
            f=Path(tmp)/"probe.json"
            metrics={"count":256,"p50_ms":2,"p99_ms":5,"max_ms":8}
            row=dict(mode="serial",warm=True,rounds=256,bytes_written=256*40960,
                     start_unix_ns=1000000000,end_unix_ns=2000000000,
                     files={n:{"sync":dict(metrics)} for n in ("redo","binlog")})
            f.write_text(json.dumps(row))
            self.assertTrue(gate.inspect_probe(f,3,True)["pass_probe"])
            row["files"]["redo"]["sync"]["max_ms"]=100
            f.write_text(json.dumps(row))
            self.assertTrue(gate.inspect_probe(f,3,True)["pass_probe"])
            self.assertTrue(gate.inspect_probe(f,3,True)["extreme_tail_warning"])
            row["files"]["redo"]["sync"]["p99_ms"]=15
            f.write_text(json.dumps(row))
            self.assertFalse(gate.inspect_probe(f,3,True)["pass_probe"])
            with self.assertRaisesRegex(ValueError,"not adjacent"):
                gate.inspect_probe(f,20,True)
    def test_native_stability_rejects_log_tail_variation(self):
        arms=[dict(name=f"A{i}",commit_p99_ms=16,redo_sync_p99_ms=2,
                   binlog_sync_p99_ms=2,health_queue_drops=0,sos_queue_drops=0,
                   rejected=0,sos_p99_ms=20,pre=dict(p99_ms=3,max_ms=5),
                   post=dict(p99_ms=3,max_ms=5)) for i in range(1,5)]
        r=gate.native_stability(arms)
        self.assertTrue(r["stability_checks_pass"])
        self.assertFalse(r["comparison_eligible"])
        arms[-1]["redo_sync_p99_ms"]=6
        arms[-1]["sos_queue_drops"]=1
        r=gate.native_stability(arms)
        self.assertFalse(r["stability_checks_pass"])
        self.assertEqual(r["ratios"]["redo_sync_p99_ms"],3)
        self.assertEqual(len(r["reasons"]),2)

    def test_guest_counter_reset(self):
        with tempfile.TemporaryDirectory() as tmp:
            a,b=Path(tmp)/"a",Path(tmp)/"b"
            x=[0]*17;x[15]=10;x[16]=40
            a.write_text(" ".join(map(str,x)));x[15]=9
            b.write_text(" ".join(map(str,x)))
            with self.assertRaisesRegex(ValueError,"counter reset"):
                gate.barriers.disk_delta(a,b)

if __name__=="__main__":unittest.main()
