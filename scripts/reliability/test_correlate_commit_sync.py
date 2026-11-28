import importlib.util
from pathlib import Path
import tempfile
import unittest

spec = importlib.util.spec_from_file_location(
    "correlate_commit_sync", Path(__file__).with_name("correlate-commit-sync.py")
)
sync = importlib.util.module_from_spec(spec)
spec.loader.exec_module(sync)


class SyncCorrelationTest(unittest.TestCase):
    def test_classification_and_union(self):
        with tempfile.TemporaryDirectory() as temp:
            path = Path(temp) / "trace.1"
            path.write_text(
                "100.000000 fsync(3</db/#innodb_redo/#ib_redo1>) = 0 <0.004000>\n"
                "100.002000 fdatasync(4</db/binlog.000003>) = 0 <0.005000>\n"
                "100.006000 fsync(5</db/#ib_16384_0.dblwr>) = 0 <0.004000>\n"
                "100.009000 fsync(6</db/table.ibd>) = 0 <0.004000>\n"
                "100.030000 fsync(7</db/other>) = 0 <0.001000>\n"
            )
            events, failed = sync.read_sync([path], "binlog")
            self.assertEqual(failed, 0)
            spans = [{"lane": "sos", "start_ns": 100_001_000_000,
                      "end_ns": 100_011_000_000}]
            result = sync.correlate(spans, events)
            lane = result["lanes"]["sos"]
            self.assertEqual(lane["commit_p99_ms"], 10)
            self.assertEqual(result["sync_events_in_range"]["other"], 0)
            overlap = lane["tail"]["overlap"]
            self.assertEqual(overlap["redo"]["mean_overlap_ms"], 3)
            self.assertEqual(overlap["data"]["mean_overlap_ms"], 2)
            self.assertEqual(overlap["any_sync"]["mean_overlap_ms"], 10)
            self.assertEqual(overlap["log_and_page_sync"]["mean_overlap_ms"], 1)

    def test_missing_and_unparseable_events(self):
        with tempfile.TemporaryDirectory() as temp:
            path = Path(temp) / "trace.1"
            path.write_text("100.000000 fsync(3) = 0 <0.004000>\n")
            with self.assertRaisesRegex(ValueError, "unparsed sync"):
                sync.read_sync([path], "binlog")
            path.write_text(
                "100.000000 fsync(3</db/ibdata1>) = -1 EIO (Input/output error) <0.004000>\n"
            )
            _, failed = sync.read_sync([path], "binlog")
            self.assertEqual(failed, 1)

    def test_custom_binlog_and_other(self):
        self.assertEqual(sync.classify("/db/mysql-bin.000001", "mysql-bin"), "binlog")
        self.assertEqual(sync.classify("/db/binlog.index", "binlog"), "other")
        self.assertEqual(sync.classify("/db/undo_001", "binlog"), "undo")
        self.assertEqual(sync.classify("/db/ib_logfile0", "binlog"), "redo")


if __name__ == "__main__":
    unittest.main()
