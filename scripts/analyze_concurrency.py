#!/usr/bin/env python3
"""Summarise scripts/run_concurrency.sh output into docs/results/.

Writes:
  docs/results/concurrency_summary.csv   sweep: D0/P1/RR/LC x 25/50/100 clients (mean of repeats)
  docs/results/hold100.csv               100 simultaneous connections held open (RR, LC)
  docs/results/concurrency.md            both tables in markdown
  docs/results/latency_vs_concurrency.png
"""

from __future__ import annotations

import glob
import json
from pathlib import Path

import matplotlib

matplotlib.use("Agg")
import matplotlib.pyplot as plt
import pandas as pd

from analyze import df_to_markdown

RESULTS_DIR = Path("results")
OUT_DIR = Path("docs/results")
MODES = ["D0", "P1", "RR", "LC"]
COLORS = {"D0": "#2f855a", "P1": "#718096", "RR": "#2b6cb0", "LC": "#dd6b20"}


def analyze_sweep() -> pd.DataFrame:
    rows = []
    for f in sorted(glob.glob(str(RESULTS_DIR / "conc_*_c*_r*.csv"))):
        _, mode, conc, run = Path(f).stem.split("_")
        df = pd.read_csv(f)
        if df.empty:
            continue
        start = pd.to_datetime(df["start_time_utc"], utc=True)
        end = (start + pd.to_timedelta(df["latency_ms"], unit="ms")).max()
        elapsed = max((end - start.min()).total_seconds(), 1e-6)
        ok = df[df["outcome"] == "ok"]
        counts = ok["backend_id"].value_counts()
        rows.append({
            "mode": mode,
            "concurrency": int(conc[1:]),
            "run": run,
            "total": len(df),
            "ok": len(ok),
            "rps": len(ok) / elapsed,
            "p50_ms": ok["latency_ms"].quantile(0.50),
            "p95_ms": ok["latency_ms"].quantile(0.95),
            "p99_ms": ok["latency_ms"].quantile(0.99),
            "connect_p50_ms": ok["connect_ms"].quantile(0.50),
            "backend_min": int(counts.min()) if len(counts) else 0,
            "backend_max": int(counts.max()) if len(counts) else 0,
        })
    runs = pd.DataFrame(rows)
    if runs.empty:
        return runs
    g = (
        runs.groupby(["mode", "concurrency"])
        .agg(
            runs=("run", "count"),
            total_requests=("total", "sum"),
            ok_requests=("ok", "sum"),
            rps_mean=("rps", "mean"),
            rps_std=("rps", "std"),
            p50_ms_mean=("p50_ms", "mean"),
            p95_ms_mean=("p95_ms", "mean"),
            p99_ms_mean=("p99_ms", "mean"),
            p99_ms_std=("p99_ms", "std"),
            connect_p50_ms=("connect_p50_ms", "mean"),
            per_backend_min=("backend_min", "min"),
            per_backend_max=("backend_max", "max"),
        )
        .reset_index()
    )
    g["success_rate_pct"] = 100.0 * g["ok_requests"] / g["total_requests"]
    g["mode"] = pd.Categorical(g["mode"], MODES, ordered=True)
    return g.sort_values(["concurrency", "mode"]).reset_index(drop=True)


def analyze_hold() -> pd.DataFrame:
    rows = []
    for mode in ["RR", "LC"]:
        p = RESULTS_DIR / f"hold100_{mode}.json"
        if not p.exists():
            continue
        s = json.loads(p.read_text(encoding="utf-8"))
        peak = s["peak_active_per_backend"] or {}
        rows.append({
            "mode": mode,
            "clients": s["clients"],
            "ok": s["ok"],
            "failed": s["failed"],
            "peak_active_total": s["peak_active_total"],
            "peak_active_per_backend": "/".join(str(v) for _, v in sorted(peak.items())),
            "open_fds_before": s["fds_before"],
            "open_fds_peak": s["peak_open_fds"],
            "open_fds_after": s["fds_after"],
            "active_after": s["active_after"],
            "connect_window": f"{s['first_start']} .. {s['last_start']}",
            "latency_p50_ms": s["latency_ms_p50"],
            "latency_max_ms": s["latency_ms_max"],
        })
    return pd.DataFrame(rows)


def plot_sweep(g: pd.DataFrame) -> None:
    fig, axes = plt.subplots(1, 2, figsize=(11, 4.5))
    for mode in MODES:
        d = g[g["mode"] == mode]
        if d.empty:
            continue
        axes[0].errorbar(d["concurrency"], d["p99_ms_mean"], yerr=d["p99_ms_std"].fillna(0),
                         marker="o", capsize=3, label=mode, color=COLORS[mode])
        axes[1].errorbar(d["concurrency"], d["rps_mean"], yerr=d["rps_std"].fillna(0),
                         marker="o", capsize=3, label=mode, color=COLORS[mode])
    axes[0].axhline(50, color="#a0aec0", linestyle=":", linewidth=1)
    axes[0].set_title("W1: p99 Completion Latency vs Concurrent Clients")
    axes[0].set_ylabel("p99 latency (ms)")
    axes[1].set_title("W1: Throughput vs Concurrent Clients (400 req/run)")
    axes[1].set_ylabel("Completed requests / s")
    for ax in axes:
        ax.set_xlabel("Concurrent clients")
        ax.set_xticks(sorted(g["concurrency"].unique()))
        ax.grid(linestyle="--", alpha=0.4)
        ax.legend(fontsize=8.5)
    axes[0].set_ylim(bottom=0)
    axes[1].set_ylim(bottom=0)
    fig.tight_layout()
    fig.savefig(OUT_DIR / "latency_vs_concurrency.png", dpi=150)
    plt.close(fig)


def main() -> None:
    OUT_DIR.mkdir(parents=True, exist_ok=True)
    g = analyze_sweep()
    h = analyze_hold()
    lines = ["# Concurrency Experiments\n"]
    if not g.empty:
        g.round(3).to_csv(OUT_DIR / "concurrency_summary.csv", index=False)
        plot_sweep(g)
        lines += [f"## W1 Sweep: 25 / 50 / 100 Concurrent Clients (Mean of {int(g['runs'].max())} Repeats)\n",
                  df_to_markdown(g.round(3)), ""]
        print(g.round(3).to_string(index=False))
    if not h.empty:
        h.to_csv(OUT_DIR / "hold100.csv", index=False)
        lines += ["\n## 100 Simultaneous Connections Held Open (REQ 3000 ms, 4096 B)\n",
                  df_to_markdown(h), ""]
        print(h.to_string(index=False))
    (OUT_DIR / "concurrency.md").write_text("\n".join(lines), encoding="utf-8")


if __name__ == "__main__":
    main()
