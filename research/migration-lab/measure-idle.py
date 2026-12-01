"""Measure readiness and idle RSS/PSS of a local process with no live services."""
import json
import os
import pathlib
import subprocess
import sys
import time

def snap(pid):
    origin = pathlib.Path(f'/proc/{pid}')
    text = (origin / 'smaps_rollup').read_text()
    mem = {name: int(value.split()[0]) for name, value in (x.split(':', 1) for x in text.splitlines() if x.startswith(('Rss:', 'Pss:', 'Private_Dirty:', 'Private_Clean:')))}
    fields = (origin / 'stat').read_text().rsplit(')', 1)[1].split()
    cpu = (int(fields[11]) + int(fields[12])) * 1000 / os.sysconf('SC_CLK_TCK')
    return mem, cpu

start = time.perf_counter()
with subprocess.Popen(sys.argv[1:], stdout=subprocess.PIPE, text=True) as child:
    try:
        ready = child.stdout.readline().strip()
        if ready != 'ready':
            raise RuntimeError(ready)
        ready_ms = (time.perf_counter() - start) * 1000
        _, cpu = snap(child.pid)
        time.sleep(3)
        memory, end = snap(child.pid)
        print(json.dumps({'readyMs': ready_ms, 'idleCpuMs': end-cpu, 'idleSampleMs': 3000, 'memoryKiB': memory}))
    finally:
        child.terminate()
