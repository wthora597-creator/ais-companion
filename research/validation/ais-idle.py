"""Measure AIS2API management readiness with a fresh, credential-free profile."""
import hashlib
import json
import os
import pathlib
import socket
import statistics
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.request

def smaps(pid):
    with open(f'/proc/{pid}/smaps_rollup') as source:
        return {line.split(':')[0]: int(line.split()[1]) for line in source
                if line.startswith(('Pss:', 'Rss:', 'Private_Clean:', 'Private_Dirty:'))}

def cpu_ms(pid):
    fields = pathlib.Path(f'/proc/{pid}/stat').read_text().rsplit(')', 1)[1].split()
    return (int(fields[11]) + int(fields[12])) / os.sysconf('SC_CLK_TCK') * 1000

def free_port():
    with socket.socket() as sock:
        sock.bind(('127.0.0.1', 0))
        return sock.getsockname()[1]

def run(binary, idle_seconds):
    with tempfile.TemporaryDirectory(prefix='ais-bench-') as directory:
        port, preview = free_port(), free_port()
        while port == preview:
            preview = free_port()
        env = dict(os.environ, AUTO_START='false', LOG_FILE='false',
                   PREVIEW_LISTEN_ADDR=f'127.0.0.1:{preview}', XDG_CACHE_HOME=directory)
        start = time.perf_counter()
        process = subprocess.Popen([str(binary), '-listen', f'127.0.0.1:{port}', '-open-ui=false'],
                                   cwd=directory, env=env, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        try:
            for _ in range(1000):
                if process.poll() is not None:
                    raise RuntimeError(f'AIS2API exited {process.returncode} before readiness')
                try:
                    with urllib.request.urlopen(f'http://127.0.0.1:{port}/health', timeout=0.3) as response:
                        health = json.load(response)
                        break
                except (OSError, ValueError):
                    time.sleep(0.003)
            else:
                raise TimeoutError('health not reached')
            ready_ms = round((time.perf_counter() - start) * 1000, 2)
            if idle_seconds:
                time.sleep(0.25)
                initial_cpu = cpu_ms(process.pid)
                time.sleep(idle_seconds)
                peak = next(line.split()[1] for line in pathlib.Path(f'/proc/{process.pid}/status').read_text().splitlines() if line.startswith('VmHWM:'))
                return dict(ready_ms=ready_ms, health=health, rss_hwm_kib=int(peak), idle_seconds=idle_seconds,
                            idle_cpu_ms=cpu_ms(process.pid) - initial_cpu, memory_kib=smaps(process.pid))
            return ready_ms
        finally:
            process.terminate()
            try:
                process.wait(timeout=2)
            except subprocess.TimeoutExpired:
                process.kill()
                process.wait()

binary = pathlib.Path(sys.argv[1]).resolve()
with binary.open('rb') as source:
    digest = hashlib.file_digest(source, 'sha256').hexdigest()
samples = [run(binary, 0) for _ in range(12)]
print(json.dumps(dict(file=binary.name, sha256=digest, bytes=binary.stat().st_size,
                     ready_median_ms=statistics.median(samples), startup_samples_ms=samples,
                     idle=run(binary, 5)), ensure_ascii=False))
