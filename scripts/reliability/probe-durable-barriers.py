#!/usr/bin/env python3
"""Measure fsync competition on private preallocated files (not MySQL data).

Equal bytes, operation counts and fsync counts in serial/concurrent arms.
File creation/allocation is excluded, all writes are bounded and overwritten.
"""
import argparse
import json
import os
from pathlib import Path
from statistics import mean
from threading import Barrier, Thread
from time import perf_counter_ns
from collections import defaultdict


def stats(values):
    a=sorted(values)
    return dict(count=len(a),mean_ms=mean(a)/1e6,p50_ms=a[(len(a)+1)//2-1]/1e6,
                p99_ms=a[(len(a)*99+99)//100-1]/1e6,max_ms=a[-1]/1e6)


def run(root, mode, rounds, warm=False):
    root.mkdir(mode=0o700)
    names=("redo","binlog")
    block={"redo":8192,"binlog":32768}
    data={n:os.urandom(block[n]) for n in names}
    fds={}
    rows=defaultdict(list)
    errors=[]
    size=8*1024*1024
    try:
        for n in names:
            fd=os.open(root/n,os.O_CREAT|os.O_EXCL|os.O_RDWR,0o600)
            fds[n]=fd
            os.posix_fallocate(fd,0,size)
            if warm:
                chunk=os.urandom(1024*1024)
                for offset in range(0,size,len(chunk)):
                    if os.pwrite(fd,chunk,offset)!=len(chunk):
                        raise IOError("short initial write")
            os.fsync(fd)
        def one(n,i):
            fd=fds[n]
            start=perf_counter_ns()
            if os.pwrite(fd,data[n],i*block[n]%size)!=block[n]:
                raise IOError("short write")
            before=perf_counter_ns()
            os.fsync(fd)
            end=perf_counter_ns()
            rows[n].append((before-start,end-before,end-start))
        start=perf_counter_ns()
        if mode=="serial":
            for i in range(rounds):
                for n in names:one(n,i)
        else:
            gate=Barrier(2,timeout=30)
            def worker(n):
                try:
                    for i in range(rounds):
                        gate.wait()
                        one(n,i)
                except BaseException as exc:
                    errors.append(str(exc))
                    gate.abort()
            threads=[Thread(target=worker,args=(n,)) for n in names]
            for t in threads:t.start()
            for t in threads:t.join()
            if errors:raise RuntimeError(errors)
        elapsed=perf_counter_ns()-start
        if any(len(rows[n])!=rounds for n in names):
            raise ValueError("incomplete probe")
        return dict(mode=mode,warm=warm,rounds=rounds,wall_ms=elapsed/1e6,
                    bytes_written=sum(block.values())*rounds,
                    files={n:{"write":stats([a for a,b,c in rows[n]]),
                             "sync":stats([b for a,b,c in rows[n]]),
                             "total":stats([c for a,b,c in rows[n]])} for n in names})
    finally:
        for fd in fds.values():os.close(fd)
        for n in fds:(root/n).unlink()
        root.rmdir()


if __name__=="__main__":
    p=argparse.ArgumentParser(description=__doc__)
    p.add_argument("root",type=Path,help="new, disposable parent directory")
    p.add_argument("--rounds",type=int,default=512)
    p.add_argument("--warm",action="store_true",help="initialize every byte before timing")
    a=p.parse_args()
    if not 16<=a.rounds<=4096:p.error("rounds must be between 16 and 4096")
    a.root.mkdir(mode=0o700)
    try:
        for i,mode in enumerate(("serial","concurrent","concurrent","serial")):
            print(json.dumps(run(a.root/str(i),mode,a.rounds,a.warm)),flush=True)
    finally:
        a.root.rmdir()
