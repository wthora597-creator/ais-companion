"""Verify a companion process through its owner pipe and HTTP contract."""
from __future__ import annotations

import argparse
import concurrent.futures
from contextlib import closing
import ctypes
import hashlib
import http.client
import json
import os
from pathlib import Path
import secrets
import socket
import statistics
import subprocess
import sys
import time

if os.name == "nt":
    from ctypes import wintypes

ROOT = Path(__file__).resolve().parents[1]

def timestamp():
    return time.perf_counter_ns()

def ms(start):
    return round((timestamp() - start) / 1_000_000, 3)

def run_http(port, method, endpoint, key=None, body=None):
    connection = http.client.HTTPConnection("127.0.0.1", port, timeout=5)
    headers = {"Content-Type": "application/json"}
    if key:
        headers["Authorization"] = "Bearer " + key
    connection.request(method, endpoint, body, headers)
    return connection, connection.getresponse()

def get(port, endpoint, key=None):
    connection, response = run_http(port, "GET", endpoint, key)
    with closing(connection):
        return response.status, json.load(response)

def _parse_ps_time_ms(value: str) -> float | None:
    text = value.strip()
    if not text:
        return None
    try:
        days = 0
        if "-" in text:
            day_part, text = text.split("-", 1)
            days = int(day_part)
        parts = text.split(":")
        if len(parts) == 2:
            hours, minutes, seconds = 0, int(parts[0]), float(parts[1])
        elif len(parts) == 3:
            hours, minutes, seconds = int(parts[0]), int(parts[1]), float(parts[2])
        else:
            return None
        total_sec = ((days * 24 + hours) * 60 + minutes) * 60 + seconds
        return round(total_sec * 1000.0, 3)
    except ValueError:
        return None


def memory(process_id):
    if os.name == "nt":
        class Counters(ctypes.Structure):
            _fields_ = [("cb", wintypes.DWORD), ("pageFaults", wintypes.DWORD)] + [
                (name, ctypes.c_size_t) for name in
                ("peak", "working", "poolPeak", "pool", "poolNonPeak", "poolNon",
                 "pagefile", "pagefilePeak", "private")]
        open_process = ctypes.windll.kernel32.OpenProcess
        open_process.restype = wintypes.HANDLE
        close_handle = ctypes.windll.kernel32.CloseHandle
        close_handle.argtypes = (wintypes.HANDLE,)
        read_memory = ctypes.windll.psapi.GetProcessMemoryInfo
        read_memory.argtypes = (wintypes.HANDLE, ctypes.POINTER(Counters), wintypes.DWORD)
        read_times = ctypes.windll.kernel32.GetProcessTimes
        read_times.argtypes = (wintypes.HANDLE, *(ctypes.POINTER(wintypes.FILETIME),) * 4)
        handle = open_process(0x410, False, process_id)
        if not handle:
            raise OSError("OpenProcess failed")
        stats = Counters()
        stats.cb = ctypes.sizeof(stats)
        try:
            if not read_memory(handle, ctypes.byref(stats), stats.cb):
                raise OSError("GetProcessMemoryInfo failed")
            result = {"workingSetMiB": round(stats.working / 1048576, 3),
                      "privateUsageMiB": round(stats.private / 1048576, 3)}
            times = [wintypes.FILETIME() for _ in range(4)]
            if read_times(handle, *(ctypes.byref(value) for value in times)):
                ticks = sum((value.dwHighDateTime << 32) | value.dwLowDateTime for value in times[2:])
                result["cpuMs"] = round(ticks / 10000, 3)
            return result
        finally:
            close_handle(handle)

    if sys.platform.startswith("linux"):
        result = {}
        status_path = Path(f"/proc/{process_id}/status")
        if status_path.is_file():
            rss_kib = None
            anon_kib = None
            data_kib = None
            for line in status_path.read_text(encoding="utf-8", errors="ignore").splitlines():
                if line.startswith("VmRSS:"):
                    rss_kib = int(line.split()[1])
                elif line.startswith("RssAnon:"):
                    anon_kib = int(line.split()[1])
                elif line.startswith("VmData:"):
                    data_kib = int(line.split()[1])
            if rss_kib is not None:
                result["workingSetMiB"] = round(rss_kib / 1024, 3)
            private_kib = anon_kib if anon_kib is not None else data_kib
            if private_kib is not None:
                result["privateUsageMiB"] = round(private_kib / 1024, 3)
        stat_path = Path(f"/proc/{process_id}/stat")
        if stat_path.is_file():
            raw = stat_path.read_text(encoding="utf-8", errors="ignore")
            rparen = raw.rfind(")")
            if rparen != -1:
                fields = raw[rparen + 2:].split()
                if len(fields) >= 13:
                    utime = int(fields[11])
                    stime = int(fields[12])
                    clk_tck = os.sysconf("SC_CLK_TCK")
                    result["cpuMs"] = round((utime + stime) * 1000.0 / clk_tck, 3)
        return result

    output = subprocess.check_output(
        ["ps", "-o", "rss=,time=", "-p", str(process_id)],
        text=True,
    ).strip()
    result = {}
    if output:
        parts = output.split(None, 1)
        if parts and parts[0].isdigit():
            result["workingSetMiB"] = round(int(parts[0]) / 1024, 3)
        if len(parts) > 1:
            cpu_ms = _parse_ps_time_ms(parts[1])
            if cpu_ms is not None:
                result["cpuMs"] = cpu_ms
    return result

def generate(port, key, size, *, cancel=False, messages=None):
    if messages is None:
        messages = [{"role": "user", "content": "[ais-test:hold]" if cancel else "x" * size}]
    body = json.dumps({"model": "ais-offline", "stream": True,
                       "messages": messages}, ensure_ascii=False).encode()
    start = timestamp()
    conn, response = run_http(port, "POST", "/v1/chat/completions", key, body)
    try:
        assert response.status == 200, response.status
        text = []
        finished = 0
        first = None
        for raw in response:
            if not raw.startswith(b"data: "):
                continue
            data = raw[6:].strip()
            if data == b"[DONE]":
                assert finished == 1 and "".join(text) == "本地响应🙂"
                return {"firstDeltaMs":first, "totalMs":ms(start), "requestBytes":len(body)}
            choice = json.loads(data)["choices"][0]
            if content := choice["delta"].get("content"):
                text.append(content)
                if first is None:
                    first = ms(start)
                    if cancel:
                        return {"firstDeltaMs":first, "requestBytes":len(body)}
            if choice["finish_reason"] == "stop":
                finished += 1
        raise AssertionError("stream ended without terminator")
    finally:
        if cancel:
            try: conn.sock.shutdown(socket.SHUT_RDWR)
            except (OSError, AttributeError): pass
        response.close()
        conn.close()

def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--service", type=Path, default=ROOT / "dist/windows-1.0.0/ais-service.exe")
    parser.add_argument("--port", type=int, default=41891)
    parser.add_argument("--requests", type=int, default=100)
    args = parser.parse_args()
    key = secrets.token_urlsafe(32)
    measurements = []
    for run in range(4):
        start = timestamp()
        process = subprocess.Popen([args.service], stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                                   stderr=subprocess.PIPE, text=True, encoding="utf-8")
        try:
            process.stdin.write(json.dumps({"pairingKey": key, "listen": f"127.0.0.1:{args.port}"}) + "\n")
            process.stdin.flush()
            with concurrent.futures.ThreadPoolExecutor() as future:
                ready = future.submit(process.stdout.readline)
                try:
                    assert ready.result(15).strip() == f"ready http://127.0.0.1:{args.port}/v1"
                except BaseException:
                    process.kill()
                    raise
            cold = ms(start)
            status, identity = get(args.port, "/health")
            assert status == 200
            diag_status, diagnostics = get(args.port, "/v1/diagnostics", key)
            assert diag_status == 200
            assert get(args.port, "/v1/models")[0] == 401
            assert get(args.port, "/v1/models", key)[1]["data"][0]["id"] == "ais-offline"
            idle = memory(process.pid)
            requests = []
            for index in range(args.requests // 4):
                size = (6144, 131072, 1048576)[min(index // 10, 2)]
                requests.append({"inputTextBytes": size, **generate(args.port, key, size)})
            post = memory(process.pid)
            generate(args.port, key, 6144, cancel=True)
            time.sleep(0.05)
            generate(args.port, key, 6144)
        finally:
            if process.poll() is None:
                start = timestamp()
                process.stdin.close()
                try: process.wait(timeout=6)
                except subprocess.TimeoutExpired: process.kill(); process.wait(); raise
        assert process.returncode == 0
        measurements.append({"run":run,"readyMs":cold,"stopMs":ms(start),"idle":idle,
                             "afterRequests":post,"requests":requests})
    print(json.dumps({"serviceSha256": hashlib.sha256(args.service.read_bytes()).hexdigest(),
                      "identity":identity,"diagnostics":diagnostics,"runs":measurements,
                      "medianReadyMs":statistics.median(row["readyMs"] for row in measurements)},
                     ensure_ascii=False, indent=2))

if __name__ == "__main__":
    main()
