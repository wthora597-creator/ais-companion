"""Measure empty-profile browserless service startup and whole-tree idle on Linux."""
import argparse
from contextlib import suppress
import hashlib
import json
import os
from pathlib import Path
import signal
import socket
import statistics
import subprocess
import tempfile
import time
import urllib.request


def listen_port():
    with socket.socket() as sock:
        sock.bind(('127.0.0.1', 0))
        return sock.getsockname()[1]


def process_tree(root):
    children_by_parent = {}
    for stat in Path('/proc').glob('[0-9]*/stat'):
        try:
            state, parent, *_ = stat.read_text().rsplit(')', 1)[1].split()
        except (FileNotFoundError, ProcessLookupError, PermissionError):
            continue
        if state != 'Z':
            children_by_parent.setdefault(int(parent), []).append(int(stat.parent.name))
    members = {root}
    pending = [root]
    while pending:
        for child in children_by_parent.get(pending.pop(), []):
            if child not in members:
                members.add(child)
                pending.append(child)
    return sorted(members)


def sample(pid):
    directory = Path('/proc') / str(pid)
    smaps = {line.split(':')[0]: int(line.split()[1])
             for line in (directory / 'smaps_rollup').read_text().splitlines()
             if line.startswith(('Pss:', 'Rss:', 'Private_Clean:', 'Private_Dirty:'))}
    stat = (directory / 'stat').read_text().rsplit(')', 1)[1].split()
    hwm = next(line.split()[1] for line in (directory / 'status').read_text().splitlines()
               if line.startswith('VmHWM:'))
    return dict(pid=pid, exe=os.readlink(directory / 'exe'),
                rss_kib=smaps['Rss'], pss_kib=smaps['Pss'], rss_hwm_kib=int(hwm),
                uss_kib=smaps['Private_Clean'] + smaps['Private_Dirty'],
                cpu_ms=(int(stat[11]) + int(stat[12])) * 1000 / os.sysconf('SC_CLK_TCK'))


def totals(members):
    return {key: sum(item[key] for item in members)
            for key in ('rss_kib', 'pss_kib', 'uss_kib', 'cpu_ms')}


def cleanup(process):
    try:
        process.terminate()
        process.wait(3)
    except subprocess.TimeoutExpired:
        os.killpg(process.pid, signal.SIGKILL)
        process.wait(3)
    return process.returncode


def measure(kind, mag, cube, python, idle_seconds):
    with tempfile.TemporaryDirectory(prefix=f'ais-{kind}-') as subdir:
        run_dir = Path(subdir)
        env = dict(PATH=os.environ['PATH'], HOME=subdir, TMPDIR=subdir, XDG_CACHE_HOME=subdir,
                   LANG='C.UTF-8', PYTHONDONTWRITEBYTECODE='1')
        port = listen_port()
        if kind == 'mag':
            preview = listen_port()
            while preview == port:
                preview = listen_port()
            env.update(AUTO_START='false', LOG_FILE='false', PREVIEW_LISTEN_ADDR=f'127.0.0.1:{preview}')
            args = [mag, '-listen', f'127.0.0.1:{port}', '-open-ui=false']
        else:
            env.update(PYTHONPATH=str(cube / 'src'), AISTUDIO_DATA_DIR=str(run_dir / 'data'),
                       AISTUDIO_CONFIG_FILE=str(run_dir / 'config.yaml'),
                       AISTUDIO_PERSIST_STATS='false', AISTUDIO_PERSIST_ROTATOR='false')
            args = [python, '-m', 'uvicorn', 'aistudio_api.api.app:app', '--host', '127.0.0.1',
                    '--port', str(port), '--no-access-log']
        with (run_dir / 'server.log').open('w+') as log:
            started = time.perf_counter()
            process = subprocess.Popen(args, env=env, cwd=subdir, stdout=log, stderr=log,
                                       start_new_session=True)
            try:
                health = await_health(process, port, log)
                ready_ms = round((time.perf_counter() - started) * 1000, 3)
                pids = process_tree(process.pid)
                if kind == 'cube' and (len(pids) != 2 or not any(
                    Path(os.readlink(f'/proc/{pid}/exe')).name == 'waa-signer' for pid in pids
                )):
                    log.seek(0)
                    raise RuntimeError(f'expected real Python and signer child; found {pids}\n{log.read()}')
                result = dict(ready_ms=ready_ms, health=health, process_count=len(pids))
                if idle_seconds:
                    time.sleep(0.25)
                    before = [sample(pid) for pid in pids]
                    time.sleep(idle_seconds)
                    after = [sample(pid) for pid in process_tree(process.pid)]
                    if [item['pid'] for item in before] != [item['pid'] for item in after]:
                        raise RuntimeError('process tree changed during idle sample')
                    result.update(processes=after, tree=totals(after),
                                  idle_cpu_ms=totals(after)['cpu_ms'] - totals(before)['cpu_ms'])
            finally:
                tracked = set(process_tree(process.pid)) - {process.pid}
                result_code = cleanup(process)
                remaining = [pid for pid in tracked if Path(f'/proc/{pid}').exists()]
                if remaining:
                    for pid in remaining:
                        with suppress(ProcessLookupError):
                            if os.getpgid(pid) == process.pid:
                                os.kill(pid, signal.SIGKILL)
                    raise RuntimeError(f'child still exists after shutdown: {remaining}')
            result['exit_code'] = result_code
            return result


def await_health(process, port, log):
    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
    deadline = time.monotonic() + 12
    while time.monotonic() < deadline and process.poll() is None:
        try:
            with opener.open(f'http://127.0.0.1:{port}/health', timeout=0.4) as response:
                return json.load(response)
        except (OSError, ValueError):
            time.sleep(0.003)
    log.seek(0)
    raise RuntimeError(f'health not reached: {log.read()}')


def file_info(path):
    with path.open('rb') as handle:
        return dict(bytes=path.stat().st_size, sha256=hashlib.file_digest(handle, 'sha256').hexdigest())


def main():
    cli = argparse.ArgumentParser(description=__doc__)
    for argument in ('mag', 'cube', 'python'):
        cli.add_argument(argument, type=Path)
    cli.add_argument('--runs', type=int, default=12)
    cli.add_argument('--idle-runs', type=int, default=3)
    cli.add_argument('--idle-seconds', type=float, default=5)
    options = cli.parse_args()
    mag, cube = options.mag.resolve(), options.cube.resolve()
    # Keep the venv executable path rather than resolving to its base Python.
    paths = (mag, cube, options.python.absolute())
    result = {kind: {'startup': [], 'idle': []} for kind in ('mag', 'cube')}
    for index in range(options.runs):
        kinds = ('mag', 'cube') if index % 2 == 0 else ('cube', 'mag')
        for kind in kinds:
            result[kind]['startup'].append(measure(kind, *paths, 0))
    for index in range(options.idle_runs):
        kinds = ('mag', 'cube') if index % 2 == 0 else ('cube', 'mag')
        for kind in kinds:
            result[kind]['idle'].append(measure(kind, *paths, options.idle_seconds))
    for values in result.values():
        values['median_ready_ms'] = statistics.median(s['ready_ms'] for s in values['startup'])
        values['median_tree_idle'] = {key: statistics.median(s['tree'][key] for s in values['idle'])
                                      for key in ('rss_kib', 'pss_kib', 'uss_kib')}
    meta = dict(os=os.uname().sysname, kernel=os.uname().release, arch=os.uname().machine,
                idle_seconds=options.idle_seconds, mag_binary=file_info(mag),
                cube_binary=file_info(cube / 'waa-signer/bin/waa-signer'))
    print(json.dumps(dict(environment=meta, measurements=result), indent=2))


if __name__ == '__main__':
    main()
