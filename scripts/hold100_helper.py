#!/usr/bin/env python3
"""Hold N client connections open through the LB at the same time (objective O2 / feature F2).

Every client sends `REQ <delay_ms> <bytes>` at the same instant (threading.Barrier),
so all N connections stay ESTABLISHED for <delay_ms> while the script samples
GET /status and the LB's open file descriptors. Afterwards it checks that every
reply carries a backend id plus exactly <bytes> payload bytes, and that the
active count and FD count return to their idle baseline.

Usage: hold100_helper.py <label> <per_conn_csv> <summary_json> [clients] [delay_ms] [bytes]
"""

from __future__ import annotations

import csv
import json
import socket
import subprocess
import sys
import threading
import time
import urllib.request
from datetime import datetime, timezone

LB_HOST, LB_PORT = "127.0.0.1", 8080
STATUS_URL = "http://127.0.0.1:9090/status"


def utc_ms() -> str:
    return datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%S.%f")[:-3] + "Z"


def get_status() -> list[dict]:
    with urllib.request.urlopen(STATUS_URL, timeout=2.0) as r:
        return json.loads(r.read().decode())["backends"]


def lb_fds() -> int:
    out = subprocess.run(
        ["docker", "exec", "lb", "sh", "-c", "ls -1 /proc/1/fd | wc -l"],
        check=True, capture_output=True, text=True,
    )
    return int(out.stdout.strip())


def snapshot(phase: str) -> dict:
    bs = get_status()
    return {
        "ts": utc_ms(),
        "phase": phase,
        "open_fds": lb_fds(),
        "active_total": sum(b["active"] for b in bs),
        "active_per_backend": {b["address"]: b["active"] for b in bs},
        "healthy_backends": sum(1 for b in bs if b["healthy"]),
    }


def client(idx: int, barrier: threading.Barrier, delay_ms: int, nbytes: int, rows: list) -> None:
    row = {"conn": idx, "start_time_utc": "", "connect_ms": "", "latency_ms": "",
           "backend_id": "", "payload_bytes": 0, "outcome": "error", "error": ""}
    try:
        barrier.wait(timeout=10.0)
        row["start_time_utc"] = utc_ms()
        t0 = time.perf_counter()
        s = socket.create_connection((LB_HOST, LB_PORT), timeout=5.0)
        t_conn = time.perf_counter()
        s.settimeout(delay_ms / 1000.0 + 10.0)
        s.sendall(f"REQ {delay_ms} {nbytes}\n".encode())
        buf = bytearray()
        while True:
            chunk = s.recv(65536)
            if not chunk:
                break
            buf += chunk
        t_end = time.perf_counter()
        s.close()
        head, sep, payload = bytes(buf).partition(b"\n")
        row["connect_ms"] = round((t_conn - t0) * 1000, 3)
        row["latency_ms"] = round((t_end - t0) * 1000, 3)
        row["backend_id"] = head.decode(errors="replace").strip()
        row["payload_bytes"] = len(payload)
        if sep and len(payload) == nbytes and payload.count(0) == nbytes:
            row["outcome"] = "ok"
        else:
            row["error"] = f"bad reply: header={head[:32]!r} payload={len(payload)}"
    except Exception as exc:  # noqa: BLE001 - record any failure per connection
        row["error"] = f"{type(exc).__name__}: {exc}"
    rows[idx] = row


def main() -> None:
    label, csv_path, json_path = sys.argv[1], sys.argv[2], sys.argv[3]
    clients = int(sys.argv[4]) if len(sys.argv) > 4 else 100
    delay_ms = int(sys.argv[5]) if len(sys.argv) > 5 else 3000
    nbytes = int(sys.argv[6]) if len(sys.argv) > 6 else 4096

    snaps = [snapshot("before")]

    rows: list = [None] * clients
    barrier = threading.Barrier(clients + 1)
    threads = [threading.Thread(target=client, args=(i, barrier, delay_ms, nbytes, rows))
               for i in range(clients)]
    for t in threads:
        t.start()
    barrier.wait(timeout=10.0)
    t_burst = time.perf_counter()

    # Sample several times while every request is still sleeping inside its backend.
    peak = None
    sample_until = t_burst + delay_ms / 1000.0 * 0.8
    time.sleep(min(0.75, delay_ms / 4000.0))
    while time.perf_counter() < sample_until:
        snap = snapshot("during")
        snaps.append(snap)
        if peak is None or snap["active_total"] > peak["active_total"]:
            peak = snap
        time.sleep(0.25)

    for t in threads:
        t.join()
    time.sleep(0.5)
    snaps.append(snapshot("after"))

    with open(csv_path, "w", newline="", encoding="utf-8") as fh:
        w = csv.DictWriter(fh, fieldnames=list(rows[0].keys()))
        w.writeheader()
        w.writerows(rows)

    ok = [r for r in rows if r["outcome"] == "ok"]
    starts = sorted(r["start_time_utc"] for r in rows if r["start_time_utc"])
    lat = sorted(r["latency_ms"] for r in ok)
    per_backend: dict[str, int] = {}
    for r in ok:
        per_backend[r["backend_id"]] = per_backend.get(r["backend_id"], 0) + 1

    def pct(p: float) -> float | None:
        return lat[min(len(lat) - 1, int(round(p / 100 * (len(lat) - 1))))] if lat else None

    summary = {
        "label": label,
        "clients": clients,
        "delay_ms": delay_ms,
        "payload_bytes": nbytes,
        "ok": len(ok),
        "failed": clients - len(ok),
        "first_start": starts[0] if starts else None,
        "last_start": starts[-1] if starts else None,
        "peak_active_total": peak["active_total"] if peak else None,
        "peak_active_per_backend": peak["active_per_backend"] if peak else None,
        "peak_open_fds": max(s["open_fds"] for s in snaps if s["phase"] == "during"),
        "fds_before": snaps[0]["open_fds"],
        "fds_after": snaps[-1]["open_fds"],
        "active_after": snaps[-1]["active_total"],
        "served_per_backend": dict(sorted(per_backend.items())),
        "latency_ms_p50": pct(50),
        "latency_ms_p99": pct(99),
        "latency_ms_max": lat[-1] if lat else None,
        "errors": sorted({r["error"] for r in rows if r["error"]})[:5],
        "snapshots": snaps,
    }
    with open(json_path, "w", encoding="utf-8") as fh:
        json.dump(summary, fh, indent=2)

    print(f"[{label}] clients={clients} ok={len(ok)} failed={clients - len(ok)} "
          f"peak_active={summary['peak_active_total']} per_backend={summary['peak_active_per_backend']} "
          f"fds before/peak/after={summary['fds_before']}/{summary['peak_open_fds']}/{summary['fds_after']} "
          f"active_after={summary['active_after']} served={summary['served_per_backend']}")
    if len(ok) != clients or summary["active_after"] != 0:
        sys.exit(1)


if __name__ == "__main__":
    main()
