"""Capture a child engine process's wall time, CPU time, peak RSS and output on Linux."""
import json
import os
import subprocess
import sys
import tempfile
import time

with tempfile.TemporaryFile() as output:
    start = time.perf_counter()
    child = subprocess.Popen(sys.argv[1:], stdout=output)
    _, status, usage = os.wait4(child.pid, 0)
    child.returncode = os.waitstatus_to_exitcode(status)
    wall_ms = (time.perf_counter() - start) * 1000
    output.seek(0)
    content = output.read()
    if child.returncode:
        sys.stderr.buffer.write(content)
        sys.exit(child.returncode)
    print(json.dumps(dict(argv=sys.argv[1:], wall_ms=wall_ms, cpu_ms=(usage.ru_utime + usage.ru_stime) * 1000,
                          peak_rss_kib=usage.ru_maxrss, output=json.loads(content)), ensure_ascii=False))
