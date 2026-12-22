#!/usr/bin/env python3
"""Poll GET /status and append one row per backend per sample (planned Figure C).

Usage: status_poller.py <out_csv> <interval_s> <duration_s> [label]
Columns: ts_utc, t_s, label, backend, state, active, total
"""

from __future__ import annotations

import csv
import json
import sys
import time
import urllib.request
from datetime import datetime, timezone

STATUS_URL = "http://127.0.0.1:9090/status"


def main() -> None:
    out, interval, duration = sys.argv[1], float(sys.argv[2]), float(sys.argv[3])
    label = sys.argv[4] if len(sys.argv) > 4 else ""
    t0 = time.monotonic()
    with open(out, "w", newline="", encoding="utf-8") as fh:
        w = csv.writer(fh)
        w.writerow(["ts_utc", "t_s", "label", "backend", "state", "active", "total"])
        while (elapsed := time.monotonic() - t0) < duration:
            try:
                with urllib.request.urlopen(STATUS_URL, timeout=1.0) as r:
                    backends = json.loads(r.read().decode())["backends"]
                ts = datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%S.%f")[:-3] + "Z"
                for b in backends:
                    w.writerow([ts, f"{elapsed:.3f}", label, b["address"], b["state"], b["active"], b["total"]])
                fh.flush()
            except Exception as exc:  # noqa: BLE001 - keep polling through transient errors
                print(f"status_poller: {exc}", file=sys.stderr)
            time.sleep(max(0.0, interval - ((time.monotonic() - t0) - elapsed)))


if __name__ == "__main__":
    main()
