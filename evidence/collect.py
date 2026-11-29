"""Collect one arm inside its dedicated capped scope and PID namespace."""
import concurrent.futures
import csv
import json
import os
from pathlib import Path
import platform
import shutil
import subprocess
import sys
import threading
import time

MIB = 2**20
OUT = Path("/records")


def integer(path: Path) -> int:
    return int(path.read_text())


def scope() -> Path:
    rel = Path("/proc/self/cgroup").read_text().strip().split("::")[1]
    cg = Path("/sys/fs/cgroup") / rel.lstrip("/")
    expected = {"memory.max": 6144 * MIB, "memory.high": 5120 * MIB, "memory.swap.max": 0}
    if not cg.name.startswith("rr-evidence-") or any(integer(cg / k) != v for k, v in expected.items()):
        raise RuntimeError("Missing experiment cgroup limits")
    return cg


def host_available() -> float:
    meminfo = Path("/proc/meminfo").read_text().split("MemAvailable:")[1]
    return int(meminfo.split()[0]) / 1024


def worker(seed: int) -> None:
    scope()
    import numpy as np
    data = np.random.default_rng(seed).integers(0, 2**32, 320 * MIB, dtype=np.uint32)
    middle = data.size // 2
    data.partition(middle)
    print(int(data[middle]))


def counters(cg: Path) -> tuple:
    psi = (cg / "memory.pressure").read_text().splitlines()[0]
    assert psi.startswith("some avg10=")
    events = (cg / "memory.events").read_text().split()
    return (float(psi.split()[1].split("=")[1]), integer(cg / "memory.current"),
            int(events[events.index("oom_kill") + 1]), host_available(),
            int(events[events.index("high") + 1]), int(psi.split("total=")[1]))


def collect(arm: str) -> None:
    cg = scope()
    available = host_available()
    current = integer(cg / "memory.current")
    floor = available - (6144 - current / MIB)
    if floor < 0:
        raise RuntimeError("Insufficient host memory for calibration")
    Path("/tmp/config").write_text(f"floor_mb={floor}\nhard_mb=0\nreap_idle_claude_sessions=false\nlanguage='en'\n")
    Path("/tmp/state").mkdir()
    (OUT / "setup.json").write_text(json.dumps(dict(scope=cg.name, host_mb=available,
        scope_current=current, floor_mb=floor, kernel=platform.release(), python=sys.version,
        start_utc=time.strftime("%FT%TZ", time.gmtime()))))
    daemon = None
    if arm == "K":
        daemon = subprocess.Popen(["/ramroom", "daemon"], stdout=subprocess.DEVNULL)
        for _ in range(200):
            if Path("/tmp/state/ramroom.sock").exists():
                break
            if daemon.poll() is not None:
                raise RuntimeError("private daemon exited")
            time.sleep(.05)
        else:
            raise RuntimeError("private daemon unavailable")
    start = 0.
    def launch(agent: int) -> dict:
        cmd = [sys.executable, __file__, "worker", str(agent)]
        if arm == "K":
            cmd = ["/ramroom", "run", "--mem", "2G", "--label", f"quantile-{agent}", "--", *cmd]
        with (OUT / f"agent-{agent}.log").open("x") as log:
            gate.wait()
            result = subprocess.run(cmd, stdout=subprocess.PIPE, stderr=log, text=True)
            verdict = dict(agent=agent, seconds=time.monotonic()-start, exit=result.returncode,
                           answer=result.stdout.strip())
            (OUT / f"agent-{agent}.json").write_text(json.dumps(verdict)+"\n")
            return verdict
    def release() -> None:
        nonlocal start
        start = time.monotonic()
    gate = threading.Barrier(5, action=release)
    with concurrent.futures.ThreadPoolExecutor(4) as pool, (OUT / "samples.csv").open("x") as samples:
        futures = [pool.submit(launch, i) for i in range(1, 5)]
        writer = csv.writer(samples)
        writer.writerow(["seconds", "some_avg10", "current_bytes", "oom_kill", "host_avail_mib",
                         "high_events", "some_total_us"])
        initial = counters(cg)
        gate.wait()
        writer.writerow((0, *initial))
        while True:
            done = all(f.done() for f in futures)
            sample = counters(cg)
            writer.writerow((time.monotonic()-start, *sample))
            samples.flush()
            if done:
                break
            concurrent.futures.wait(futures, timeout=.2)
        results = [f.result() for f in futures]
        (OUT / "agents.json").write_text(json.dumps(results, indent=2)+"\n")
    if daemon:
        daemon.terminate()
        daemon.wait(timeout=10)
        shutil.copyfile('/tmp/state/ramroom.log', OUT / 'ramroom.log')


if __name__ == "__main__":
    if sys.argv[1] == "worker":
        worker(int(sys.argv[2]))
    else:
        collect(sys.argv[1])
