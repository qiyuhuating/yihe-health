import importlib.util
from pathlib import Path
import unittest

spec=importlib.util.spec_from_file_location("windows",Path(__file__).with_name("analyze-mixed-storage-windows.py"))
m=importlib.util.module_from_spec(spec)
spec.loader.exec_module(m)

class WindowsTest(unittest.TestCase):
    def test_high_and_invalid(self):
        def sample(t,n,ms):
            disk=[0]*17
            disk[15]=n
            disk[16]=ms
            return dict(unix_ns=t,monotonic_ns=t,disk=disk,mysqld_write_bytes=0)
        rows=[sample(1000000000,0,0),sample(1250000000,20,50),
              sample(1500000000,40,70),sample(1750000000,1,1)]
        valid,bad=m.guest_windows(rows)
        self.assertEqual([r["high_latency"] for r in valid],[True,False])
        self.assertEqual(bad,[1750000000])

if __name__=="__main__":unittest.main()
