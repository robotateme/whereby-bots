#!/usr/bin/env python3
"""Run a command and sample CPU/RSS for its complete Linux process tree."""

import os
import signal
import subprocess
import sys
import time
from pathlib import Path


def process_table():
    result = {}
    for path in Path("/proc").iterdir():
        if not path.name.isdigit():
            continue
        try:
            raw = (path / "stat").read_text()
            fields = raw[raw.rfind(")") + 2 :].split()
            result[int(path.name)] = (
                int(fields[1]),
                int(fields[11]) + int(fields[12]),
                int(fields[21]),
            )
        except (FileNotFoundError, PermissionError, ValueError, IndexError):
            continue
    return result


def sample_tree(root_pid):
    table = process_table()
    selected = {root_pid}
    changed = True
    while changed:
        changed = False
        for pid, (parent, _, _) in table.items():
            if parent in selected and pid not in selected:
                selected.add(pid)
                changed = True
    rows = [table[pid] for pid in selected if pid in table]
    return sum(row[1] for row in rows), sum(row[2] for row in rows)


def main(argv):
    if not argv:
        print(f"Использование: {Path(sys.argv[0]).name} COMMAND [ARG...]", file=sys.stderr)
        return 2

    child = subprocess.Popen(argv)

    def forward_interrupt(_signum, _frame):
        if child.poll() is None:
            child.send_signal(signal.SIGINT)

    signal.signal(signal.SIGINT, forward_interrupt)
    signal.signal(signal.SIGTERM, forward_interrupt)
    ticks_per_second = os.sysconf("SC_CLK_TCK")
    page_size = os.sysconf("SC_PAGE_SIZE")
    started = time.monotonic()
    previous_cpu, previous_time = sample_tree(child.pid)[0], started
    maximum_cpu = maximum_rss = 0.0
    print("elapsed_s\tcpu_percent\trss_mib", flush=True)

    while child.poll() is None:
        time.sleep(1)
        cpu_ticks, resident_pages = sample_tree(child.pid)
        now = time.monotonic()
        elapsed = now - previous_time
        cpu_percent = max(0, cpu_ticks - previous_cpu) / ticks_per_second / elapsed * 100
        rss_mib = resident_pages * page_size / (1024 * 1024)
        maximum_cpu = max(maximum_cpu, cpu_percent)
        maximum_rss = max(maximum_rss, rss_mib)
        print(f"{int(now - started)}\t{cpu_percent:.2f}\t{rss_mib:.1f}", flush=True)
        previous_cpu, previous_time = cpu_ticks, now

    status = child.wait()
    print(f"max_cpu_percent={maximum_cpu:.2f}")
    print(f"max_rss_mib={maximum_rss:.1f}")
    return status


if __name__ == "__main__":
    raise SystemExit(main(sys.argv[1:]))
