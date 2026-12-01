"""Run the same offline HTTP workload on a Windows worker or an Android test device."""
from __future__ import annotations

import argparse
from concurrent.futures import ThreadPoolExecutor
from datetime import datetime, timezone
import getpass
import hashlib
import json
import os
from pathlib import Path
import re
import secrets
import statistics
import subprocess
import time

from smoke import ROOT, generate, get, memory, ms, timestamp


def adb(args, *command):
    return subprocess.check_output([args.adb, '-s', args.android, *command], text=True,
                                   encoding='utf-8', errors='replace', timeout=25).strip()


def summarize(rows):
    result = {}
    for metric in ('firstDeltaMs', 'totalMs'):
        values = sorted(row[metric] for row in rows if metric in row)
        if values:
            result[metric] = {'p50': statistics.median(values),
                              'p95': values[(len(values) * 95 + 99) // 100 - 1]}
    return result


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--service', type=Path, default=ROOT / 'dist/windows-0.2.0/ais-service.exe')
    parser.add_argument('--android', metavar='ADB_SERIAL', help='Sample a device running the test APK')
    parser.add_argument('--adb', default='adb')
    parser.add_argument('--port', type=int, default=41892)
    parser.add_argument('--idle', nargs='*', type=int, default=[60, 300, 600], metavar='SEC')
    parser.add_argument('--background', type=int, default=900, metavar='SEC')
    parser.add_argument('--requests', type=int, default=100)
    parser.add_argument('--cancellations', type=int, default=10)
    parser.add_argument('--cycles', type=int, default=5)
    parser.add_argument('--gomemlimit', help='Optional worker environment for a controlled A/B run')
    parser.add_argument('--output', type=Path, required=True)
    args = parser.parse_args()
    if args.requests < 1 or args.cancellations < 1 or args.cycles < 1:
        parser.error('Workload counts must be positive')
    if args.background < 0 or any(value < 0 for value in args.idle):
        parser.error('Sampling times must be nonnegative')
    if args.android and args.gomemlimit:
        parser.error('--gomemlimit applies only to a Windows worker')

    port = args.port
    process = None
    started = timestamp()
    key = getpass.getpass('Android test app pairing key: ') if args.android else secrets.token_urlsafe(32)
    data = {'schema': 1, 'platform': 'android-adb' if args.android else 'windows-worker',
            'startedUtc': datetime.now(timezone.utc).isoformat(), 'samples': [], 'runs': {},
            'completed': False, 'environment': {}}
    if args.android:
        data['environment'] = {
            'abi': adb(args, 'shell', 'getprop', 'ro.product.cpu.abi'),
            'api': adb(args, 'shell', 'getprop', 'ro.build.version.sdk'),
            'kernelPageSize': adb(args, 'shell', 'getconf', 'PAGESIZE'),
            'emulator': adb(args, 'shell', 'getprop', 'ro.kernel.qemu') == '1',
        }
        port = int(adb(args, 'forward', 'tcp:0', 'tcp:41891'))
    else:
        data['environment'] = {'serviceSha256': hashlib.file_digest(args.service.open('rb'), 'sha256').hexdigest(),
                               'gomemlimit': args.gomemlimit or os.environ.get('GOMEMLIMIT', 'default'),
                               'logicalProcessors': os.cpu_count()}

    args.output.parent.mkdir(parents=True, exist_ok=True)

    def save():
        pending = args.output.with_suffix(args.output.suffix + '.tmp')
        pending.write_text(json.dumps(data, ensure_ascii=False, indent=2) + '\n', encoding='utf-8')
        pending.replace(args.output)

    def sample(stage, *, diagnostics=True):
        values = {'stage': stage, 'elapsedMs': ms(started)}
        if args.android:
            stats = adb(args, 'shell', 'dumpsys', 'meminfo', 'app.ais.local.companion')
            for field in ('PSS', 'RSS', 'SWAP PSS'):
                match = re.search(fr'TOTAL {field}:\s+(\d+)', stats)
                if match:
                    values[{'PSS': 'pssKiB', 'RSS': 'rssKiB', 'SWAP PSS': 'swapPssKiB'}[field]] = int(match[1])
        else:
            values.update(memory(process.pid))
        if diagnostics:
            status, report = get(port, '/v1/diagnostics', key)
            if status == 200:
                values['diagnostics'] = report
            else:
                values['diagnosticsStatus'] = status
        data['samples'].append(values)
        save()

    def launch(stage):
        nonlocal process
        begin = timestamp()
        env = os.environ if not args.gomemlimit else os.environ | {'GOMEMLIMIT': args.gomemlimit}
        process = subprocess.Popen([args.service], stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                                   stderr=subprocess.PIPE, text=True, encoding='utf-8', env=env)
        if stage == 'first':
            time.sleep(0.25)
            sample('worker_waiting_for_owner', diagnostics=False)
        begin = timestamp() if stage == 'first' else begin
        process.stdin.write(json.dumps({'pairingKey': key, 'listen': f'127.0.0.1:{port}'}) + '\n')
        process.stdin.flush()
        with ThreadPoolExecutor(max_workers=1) as executor:
            try:
                ready = executor.submit(process.stdout.readline).result(timeout=8).strip()
            except TimeoutError:
                process.kill()
                process.wait(timeout=5)
                raise
        if ready != f'ready http://127.0.0.1:{port}/v1':
            raise RuntimeError('Windows worker failed to start on the test port')
        elapsed = ms(begin)
        status, data['identity'] = get(port, '/health')
        assert status == 200
        return elapsed

    def stop():
        start = timestamp()
        process.stdin.close()
        try:
            process.wait(timeout=10)
        except subprocess.TimeoutExpired:
            process.kill()
            process.wait(timeout=5)
            raise
        assert process.returncode == 0, process.returncode
        reports = [line.removeprefix('diagnostics ') for line in process.stdout if line.startswith('diagnostics ')]
        process.stdout.close()
        process.stderr.close()
        return {'stopMs': ms(start), 'exit': process.returncode,
                'finalDiagnostics': json.loads(reports[-1]) if reports else None}

    def workload(name, count, size, messages=None):
        rows = [generate(port, key, size, messages=messages) for _ in range(count)]
        data['runs'][name] = {'samples': rows, 'summary': summarize(rows)}
        sample('after_' + name)

    try:
        if not args.android:
            data['firstEngineInitMs'] = launch('first')
        else:
            status, data['identity'] = get(port, '/health')
            assert status == 200
        assert get(port, '/v1/models', key)[1]['data'][0]['id'] == 'ais-offline'
        sample('engine_ready_before_generation')
        workload('session_first_request', 1, 0, [{'role': 'user', 'content': '中文 🙂 Ελληνικά العربية'}])
        workload('small', 10, 6144)
        workload('one_mib', 10, 1048576)
        history = [{'role': 'user' if index % 2 == 0 else 'assistant', 'content': 'x' * 65536}
                   for index in range(47)]
        workload('large_history', 5, 0, history)
        workload('continuous', args.requests, 6144)
        pairs = []
        for _ in range(args.cancellations):
            cancelled = generate(port, key, 0, cancel=True)
            begin = timestamp()
            retries = 0
            while True:
                try:
                    recovered = generate(port, key, 1024)
                    break
                except AssertionError as error:
                    if error.args != (429,) or ms(begin) >= 1000:
                        raise
                    retries += 1
                    time.sleep(0.005)
            pairs.append({'cancel': cancelled, 'recovery': recovered, 'busyRetries': retries,
                          'cancelToCompletionMs': ms(begin)})
        data['cancellationPairs'] = pairs
        sample('after_cancellations')
        idle_start = time.monotonic()
        for age in sorted(set(args.idle + ([args.background] if args.background else []))):
            time.sleep(max(0, idle_start + age - time.monotonic()))
            sample(f'idle_{age}s')
        workload('after_idle_recovery', 1, 6144)
        if not args.android:
            data['cycleSamples'] = [{'cycle': 1, **stop()}]
            for cycle in range(2, args.cycles + 1):
                ready = launch('cycle')
                generate(port, key, 1024)
                data['cycleSamples'].append({'cycle': cycle, 'readyMs': ready, **stop()})
                save()
        data['completed'] = True
    finally:
        if args.android:
            adb(args, 'forward', '--remove', f'tcp:{port}')
        elif process is not None and process.poll() is None:
            stop()
        save()


if __name__ == '__main__':
    main()
