"""Exercise only the upstream IPC supervisor and health methods, using no credentials."""
import asyncio
import json
from pathlib import Path
import sys
import time

from aistudio_api.infrastructure.waa.daemon import LocalSignerProcess


async def run(binary):
    supervisor = LocalSignerProcess(binary)
    try:
        started = time.perf_counter()
        initial = await supervisor.health()
        start_health_ms = (time.perf_counter() - started) * 1000
        assert initial['ok'] and initial.get('workers', 0) == 0
        child = supervisor._proc
        assert child is not None
        elapsed = time.perf_counter()
        health = await asyncio.gather(*(supervisor.health() for _ in range(100)))
        elapsed = (time.perf_counter() - elapsed) * 1000
        assert len({response['id'] for response in health}) == 100
        assert all(response['ok'] and response.get('workers', 0) == 0 for response in health)

        child.kill()
        await child.wait()
        assert child.returncode != 0
        restarted = await supervisor.health()
        assert restarted['ok'] and restarted.get('workers', 0) == 0
        replacement = supervisor._proc
        assert replacement is not None and child.pid != replacement.pid
        shutdown = time.perf_counter()
        await supervisor.stop()
        stop_ms = (time.perf_counter() - shutdown) * 1000
        assert replacement.returncode == 0 and not supervisor.is_running
        return dict(engine=initial['engine'], active_workers=initial.get('workers', 0),
                    first_health_ms=start_health_ms, concurrent_correlated_health=100,
                    concurrent_health_wall_ms=elapsed, child_crash_recovered=True,
                    replacement_exited_cleanly=True, shutdown_ms=stop_ms)
    finally:
        await supervisor.stop()


if __name__ == '__main__':
    print(json.dumps(asyncio.run(run(Path(sys.argv[1]).absolute())), indent=2))
