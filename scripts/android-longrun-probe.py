"""Real-device Android background, lock-screen, Doze, Activity-recreate, and resource curve probe."""
from __future__ import annotations

import argparse
from datetime import datetime, timezone
import json
from pathlib import Path
import re
import subprocess
import time
import urllib.request


def run_adb(*args, serial: str | None = None, timeout: int = 30) -> str:
    cmd = ["adb"]
    if serial:
        cmd.extend(["-s", serial])
    cmd.extend(args)
    return subprocess.check_output(cmd, text=True, encoding="utf-8", errors="replace", timeout=timeout).strip()


def http_get(port: int, path: str, token: str | None = None, timeout: float = 5.0):
    req = urllib.request.Request(f"http://127.0.0.1:{port}{path}")
    if token:
        req.add_header("Authorization", f"Bearer {token}")
    with urllib.request.urlopen(req, timeout=timeout) as resp:
        return resp.status, json.loads(resp.read().decode("utf-8"))


def sample_device(serial: str | None, forward_port: int, label: str, start_monotonic: float) -> dict:
    elapsed_s = round(time.monotonic() - start_monotonic, 2)
    entry = {
        "label": label,
        "utc": datetime.now(timezone.utc).isoformat(),
        "elapsed_seconds": elapsed_s,
    }
    pid = ""
    try:
        pid = run_adb("shell", "pidof", "app.ais.local.companion", serial=serial)
    except Exception:
        pid = ""
    entry["pid"] = pid
    if pid:
        mem = run_adb("shell", "dumpsys", "meminfo", "app.ais.local.companion", serial=serial)
        for key, pat in (
            ("total_pss_kib", r"TOTAL PSS:\s+(\d+)"),
            ("total_rss_kib", r"TOTAL RSS:\s+(\d+)"),
            ("java_heap_kib", r"Java Heap:\s+(\d+)"),
            ("native_heap_kib", r"Native Heap:\s+(\d+)"),
        ):
            m = re.search(pat, mem)
            if m:
                entry[key] = int(m.group(1))
        try:
            proc_status = run_adb("shell", f"cat /proc/{pid}/status", serial=serial)
            m_thr = re.search(r"Threads:\s+(\d+)", proc_status)
            if m_thr:
                entry["threads"] = int(m_thr.group(1))
        except Exception:
            pass
        try:
            fd_count = run_adb("shell", f"ls /proc/{pid}/fd 2>/dev/null | wc -l", serial=serial)
            if fd_count.isdigit():
                entry["fds"] = int(fd_count)
        except Exception:
            pass
        try:
            stat_line = run_adb("shell", f"cat /proc/{pid}/stat", serial=serial)
            parts = stat_line.rsplit(")", 1)[1].split()
            # utime (11), stime (12) in clock ticks (100Hz on Android)
            entry["cpu_ticks_user"] = int(parts[11])
            entry["cpu_ticks_sys"] = int(parts[12])
        except Exception:
            pass
    try:
        power = run_adb("shell", "dumpsys", "power", serial=serial)
        m_wake = re.search(r"mWakefulness=(\w+)", power)
        entry["wakefulness"] = m_wake.group(1) if m_wake else "unknown"
        entry["held_ais_wakelocks"] = len(re.findall(r"ais-companion:", power))
    except Exception:
        pass
    try:
        idle = run_adb("shell", "dumpsys", "deviceidle", "get", "deep", serial=serial)
        entry["doze_deep_state"] = idle
    except Exception:
        pass
    try:
        svc = run_adb("shell", "dumpsys", "activity", "services", "app.ais.local.companion", serial=serial)
        entry["is_foreground_service"] = "isForeground=true" in svc
    except Exception:
        entry["is_foreground_service"] = False
    try:
        status, health = http_get(forward_port, "/health")
        entry["health_http"] = status
        entry["service_state"] = health.get("service_state", "")
        entry["account_state"] = health.get("account_state", "")
        entry["online_models"] = health.get("online_models", 0)
        entry["version"] = health.get("version", "")
    except Exception as exc:
        entry["health_http"] = 0
        entry["health_error"] = str(exc)
    return entry


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--serial", default=None)
    parser.add_argument("--duration-seconds", type=int, default=180)
    parser.add_argument("--interval-seconds", type=int, default=30)
    parser.add_argument("--output", type=Path, required=True)
    args = parser.parse_args()

    start_mono = time.monotonic()
    model = run_adb("shell", "getprop", "ro.product.model", serial=args.serial)
    release = run_adb("shell", "getprop", "ro.build.version.release", serial=args.serial)
    abi = run_adb("shell", "getprop", "ro.product.cpu.abi", serial=args.serial)
    battery = run_adb("shell", "dumpsys", "battery", serial=args.serial)
    level_m = re.search(r"level:\s+(\d+)", battery)

    # Ensure screen is awake, launch MainActivity, and tap the real UI "启动服务" button.
    run_adb("shell", "input", "keyevent", "KEYCODE_WAKEUP", serial=args.serial)
    run_adb("shell", "wm", "dismiss-keyguard", serial=args.serial)
    run_adb("shell", "am", "start", "-n", "app.ais.local.companion/.MainActivity", serial=args.serial)
    time.sleep(2.0)
    run_adb("shell", "uiautomator", "dump", "/sdcard/ais_ui.xml", serial=args.serial)
    xml = run_adb("shell", "cat", "/sdcard/ais_ui.xml", serial=args.serial)
    m_btn = re.search(r'text="启动服务"[^>]*bounds="\[(\d+),(\d+)\]\[(\d+),(\d+)\]"', xml)
    if m_btn:
        x = (int(m_btn.group(1)) + int(m_btn.group(3))) // 2
        y = (int(m_btn.group(2)) + int(m_btn.group(4))) // 2
        run_adb("shell", "input", "tap", str(x), str(y), serial=args.serial)
        time.sleep(3.0)
    run_adb("shell", "rm", "-f", "/sdcard/ais_ui.xml", serial=args.serial)

    fwd_port = int(run_adb("forward", "tcp:0", "tcp:41891", serial=args.serial))
    report = {
        "device": f"{model} (Android {release}, {abi})",
        "started_utc": datetime.now(timezone.utc).isoformat(),
        "battery_start_pct": int(level_m.group(1)) if level_m else None,
        "planned_duration_seconds": args.duration_seconds,
        "samples": [],
        "transitions": [],
    }
    try:
        report["samples"].append(sample_device(args.serial, fwd_port, "initial_foreground", start_mono))

        # 1. Switch to Home (background) + Activity recreate cycle (3x)
        for i in range(3):
            run_adb("shell", "input", "keyevent", "KEYCODE_HOME", serial=args.serial)
            time.sleep(1.5)
            run_adb("shell", "am", "start", "-n", "app.ais.local.companion/.MainActivity", serial=args.serial)
            time.sleep(1.5)
        run_adb("shell", "input", "keyevent", "KEYCODE_HOME", serial=args.serial)
        time.sleep(2.0)
        s_bg = sample_device(args.serial, fwd_port, "after_3x_activity_recreate_background", start_mono)
        report["samples"].append(s_bg)
        report["transitions"].append({"step": "activity_recreate_3x_and_background", "health_http": s_bg.get("health_http"), "is_fgs": s_bg.get("is_foreground_service")})

        # 2. Screen off + real Doze deep idle entry and exit
        run_adb("shell", "dumpsys", "battery", "unplug", serial=args.serial)
        run_adb("shell", "input", "keyevent", "KEYCODE_SLEEP", serial=args.serial)
        time.sleep(2.0)
        try:
            run_adb("shell", "dumpsys", "deviceidle", "force-idle", "deep", serial=args.serial)
        except Exception:
            pass
        time.sleep(5.0)
        s_doze = sample_device(args.serial, fwd_port, "in_deep_doze_screen_off", start_mono)
        report["samples"].append(s_doze)

        # Exit Doze & wake screen
        try:
            run_adb("shell", "dumpsys", "deviceidle", "unforce", serial=args.serial)
            run_adb("shell", "dumpsys", "battery", "reset", serial=args.serial)
        except Exception:
            pass
        run_adb("shell", "input", "keyevent", "KEYCODE_WAKEUP", serial=args.serial)
        time.sleep(3.0)
        s_wake = sample_device(args.serial, fwd_port, "after_doze_exit_wakeup", start_mono)
        report["samples"].append(s_wake)
        report["transitions"].append({
            "step": "deep_doze_enter_and_exit",
            "doze_state_seen": s_doze.get("doze_deep_state"),
            "health_in_doze": s_doze.get("health_http"),
            "health_after_wake": s_wake.get("health_http"),
            "wakelocks_after_wake": s_wake.get("held_ais_wakelocks"),
        })

        # 3. Sustained background sampling until duration_seconds elapses
        end_mono = start_mono + args.duration_seconds
        idx = 1
        while time.monotonic() < end_mono:
            sleep_for = min(args.interval_seconds, max(1.0, end_mono - time.monotonic()))
            time.sleep(sleep_for)
            report["samples"].append(sample_device(args.serial, fwd_port, f"sustained_bg_sample_{idx}", start_mono))
            idx += 1

        report["completed_utc"] = datetime.now(timezone.utc).isoformat()
        report["actual_duration_seconds"] = round(time.monotonic() - start_mono, 2)
        batt_end = run_adb("shell", "dumpsys", "battery", serial=args.serial)
        level_end = re.search(r"level:\s+(\d+)", batt_end)
        report["battery_end_pct"] = int(level_end.group(1)) if level_end else None

        args.output.parent.mkdir(parents=True, exist_ok=True)
        args.output.write_text(json.dumps(report, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
        print(json.dumps({
            "actual_duration_seconds": report["actual_duration_seconds"],
            "sample_count": len(report["samples"]),
            "transitions": report["transitions"],
            "last_sample": report["samples"][-1],
        }, ensure_ascii=False, indent=2))
    finally:
        try:
            run_adb("shell", "dumpsys", "deviceidle", "unforce", serial=args.serial)
            run_adb("shell", "dumpsys", "battery", "reset", serial=args.serial)
        except Exception:
            pass
        try:
            run_adb("forward", "--remove", f"tcp:{fwd_port}", serial=args.serial)
        except Exception:
            pass


if __name__ == "__main__":
    main()
