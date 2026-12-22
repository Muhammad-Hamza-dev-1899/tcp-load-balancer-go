#!/usr/bin/env python3
"""Aggregate loadgen CSVs, LB logs, and leak checks into docs/results/ tables and plots."""

from __future__ import annotations

import glob
import json
import os
import re
import shutil
from datetime import datetime
from pathlib import Path

import matplotlib

matplotlib.use("Agg")
import matplotlib.pyplot as plt
import pandas as pd

RESULTS_DIR = Path("results")
OUT_DIR = Path("docs/results")

HEALTH_RE = re.compile(
    r"health:\s+ts=(\S+)\s+backend=(\S+)\s+state=(UP|DOWN)\s+streak=\d+\s+reason=(.*)"
)
EVENT_RE = re.compile(r"^ts=(\S+)\s+(.*)$")


def parse_ts(ts_str: str) -> pd.Timestamp:
    return pd.to_datetime(ts_str, utc=True)


def parse_events_log(path: Path) -> list[tuple[pd.Timestamp, str]]:
    out = []
    if not path.exists():
        return out
    for line in path.read_text(encoding="utf-8").splitlines():
        m = EVENT_RE.match(line.strip())
        if m:
            out.append((parse_ts(m.group(1)), m.group(2)))
    return out


def parse_health_log(path: Path) -> list[dict]:
    events = []
    if not path.exists():
        return events
    for line in path.read_text(encoding="utf-8").splitlines():
        m = HEALTH_RE.search(line)
        if m:
            events.append(
                {
                    "ts": parse_ts(m.group(1)),
                    "backend": m.group(2),
                    "state": m.group(3),
                    "reason": m.group(4).strip(),
                }
            )
    return events


def analyze_matrix() -> tuple[pd.DataFrame, pd.DataFrame, dict[tuple[str, str], pd.DataFrame]]:
    pattern = str(RESULTS_DIR / "matrix_*_*_r*.csv")
    files = sorted(glob.glob(pattern))
    run_rows = []
    raw_by_mode_workload: dict[tuple[str, str], list[pd.DataFrame]] = {}
    backend_rows = []

    for f in files:
        name = Path(f).stem  # matrix_<MODE>_<WORKLOAD>_r<N>
        parts = name.split("_")
        mode, workload, run_tag = parts[1], parts[2], parts[3]
        df = pd.read_csv(f)
        if df.empty:
            continue

        df["start_dt"] = pd.to_datetime(df["start_time_utc"], utc=True)
        # Estimate wall span from first start to last completion.
        t_start = df["start_dt"].min()
        t_end = (df["start_dt"] + pd.to_timedelta(df["latency_ms"], unit="ms")).max()
        elapsed_s = max((t_end - t_start).total_seconds(), 1e-6)

        ok_df = df[df["outcome"] == "ok"]
        total = len(df)
        ok_n = len(ok_df)
        total_bytes = df["bytes_sent"].sum() + df["bytes_recv"].sum()

        run_rows.append(
            {
                "mode": mode,
                "workload": workload,
                "run": run_tag,
                "total": total,
                "ok": ok_n,
                "success_rate_pct": 100.0 * ok_n / total,
                "rps": ok_n / elapsed_s,
                "mib_s": (total_bytes / (1024.0 * 1024.0)) / elapsed_s,
                "p50_ms": ok_df["latency_ms"].quantile(0.50) if ok_n else float("nan"),
                "p95_ms": ok_df["latency_ms"].quantile(0.95) if ok_n else float("nan"),
                "p99_ms": ok_df["latency_ms"].quantile(0.99) if ok_n else float("nan"),
                "ttfb_p50_ms": ok_df["ttfb_ms"].quantile(0.50) if ok_n else float("nan"),
                "connect_p50_ms": ok_df["connect_ms"].quantile(0.50) if ok_n else float("nan"),
            }
        )
        raw_by_mode_workload.setdefault((mode, workload), []).append(df)

        for bid, cnt in ok_df["backend_id"].value_counts().items():
            backend_rows.append(
                {"mode": mode, "workload": workload, "run": run_tag, "backend_id": bid, "count": int(cnt)}
            )

    runs_df = pd.DataFrame(run_rows)
    grouped = (
        runs_df.groupby(["mode", "workload"], sort=False)
        .agg(
            runs=("run", "count"),
            total_requests=("total", "sum"),
            ok_requests=("ok", "sum"),
            success_rate_pct=("success_rate_pct", "mean"),
            rps_mean=("rps", "mean"),
            rps_std=("rps", "std"),
            mib_s_mean=("mib_s", "mean"),
            p50_ms_mean=("p50_ms", "mean"),
            p50_ms_std=("p50_ms", "std"),
            p95_ms_mean=("p95_ms", "mean"),
            p95_ms_std=("p95_ms", "std"),
            p99_ms_mean=("p99_ms", "mean"),
            p99_ms_std=("p99_ms", "std"),
            ttfb_p50_ms=("ttfb_p50_ms", "mean"),
            connect_p50_ms=("connect_p50_ms", "mean"),
        )
        .reset_index()
    )

    order_map = {
        ("D0", "W1"): 0,
        ("P1", "W1"): 1,
        ("RR", "W1"): 2,
        ("LC", "W1"): 3,
        ("RR", "W2"): 4,
        ("LC", "W2"): 5,
        ("D0", "W3"): 6,
        ("P1", "W3"): 7,
    }
    grouped["sort_k"] = grouped.apply(lambda r: order_map.get((r["mode"], r["workload"]), 99), axis=1)
    grouped = grouped.sort_values("sort_k").drop(columns=["sort_k"]).reset_index(drop=True)

    bdf = pd.DataFrame(backend_rows)
    if not bdf.empty:
        bsum = (
            bdf.groupby(["mode", "workload", "backend_id"])["count"]
            .agg(["sum", "mean"])
            .reset_index()
        )
    else:
        bsum = pd.DataFrame()

    merged_raw = {k: pd.concat(v, ignore_index=True) for k, v in raw_by_mode_workload.items()}
    return grouped, bsum, merged_raw


def analyze_failures(results_dir: Path = RESULTS_DIR) -> tuple[pd.DataFrame, dict[str, dict]]:
    """Analyse one run of scripts/run_failures.sh (files in results_dir)."""
    scenarios = ["s1", "s2", "s3a", "s3b", "s4"]
    rows = []
    details: dict[str, dict] = {}

    for sc in scenarios:
        ev = parse_events_log(results_dir / f"{sc}_events.log")
        hl = parse_health_log(results_dir / f"{sc}_lb.log")
        csv_path = results_dir / f"{sc}_load.csv"
        df = pd.read_csv(csv_path) if csv_path.exists() else pd.DataFrame()

        inject_ts = ev[0][0] if len(ev) >= 1 else None
        recover_ts = ev[1][0] if len(ev) >= 2 else None

        # Compute detection/recovery timestamps after injection/recovery actions.
        down_events = [
            e for e in hl if e["state"] == "DOWN" and inject_ts is not None and e["ts"] >= inject_ts
        ]
        up_events = [
            e for e in hl if e["state"] == "UP" and recover_ts is not None and e["ts"] >= recover_ts
        ]

        if sc == "s4":
            # Fail-closed starts when the 4th backend is marked DOWN. Recovery is measured
            # from restarting backend-1 alone (approved scope) to its first UP.
            det_ts = down_events[3]["ts"] if len(down_events) >= 4 else (down_events[-1]["ts"] if down_events else None)
            rec_ts = up_events[0]["ts"] if up_events else None
        else:
            det_ts = down_events[0]["ts"] if down_events else None
            rec_ts = up_events[0]["ts"] if up_events else None

        det_ms = (det_ts - inject_ts).total_seconds() * 1000.0 if (det_ts and inject_ts) else float("nan")
        rec_ms = (rec_ts - recover_ts).total_seconds() * 1000.0 if (rec_ts and recover_ts) else float("nan")

        total = len(df)
        failed = int((df["outcome"] != "ok").sum()) if not df.empty else 0
        ok = total - failed
        max_lat = float(df["latency_ms"].max()) if not df.empty else float("nan")

        # Correctness check: no new request may be served by backend-2 between the
        # LB marking it DOWN and marking it UP again (S4: by any backend).
        served_while_down = None
        if not df.empty and det_ts is not None and rec_ts is not None:
            st = pd.to_datetime(df["start_time_utc"], utc=True)
            win = (st > det_ts) & (st < rec_ts) & (df["outcome"] == "ok")
            if sc != "s4":
                win &= df["backend_id"] == "backend-2"
            served_while_down = int(win.sum())

        probe_mode = "tcp_connect" if sc == "s3b" else "app"
        note = ""
        if sc == "s3b":
            note = "control: backend stayed UP; paused traffic timed out"
        elif sc == "s2":
            note = "connect_timeout retry bridged detection window"
        elif sc == "s4":
            note = "all 4 DOWN -> immediate fail-closed; backend-1 restarted alone"

        rows.append(
            {
                "scenario": sc.upper() if sc != "s3a" and sc != "s3b" else sc[:2].upper() + sc[2],
                "probe_mode": probe_mode,
                "detection_time_ms": round(det_ms, 1) if pd.notna(det_ms) else None,
                "recovery_time_ms": round(rec_ms, 1) if pd.notna(rec_ms) else None,
                "total_requests": total,
                "ok_requests": ok,
                "failed_requests": failed,
                "max_latency_ms": round(max_lat, 1) if pd.notna(max_lat) else None,
                "served_by_down_backend": served_while_down,
                "note": note,
            }
        )
        details[sc] = {
            "df": df,
            "inject_ts": inject_ts,
            "recover_ts": recover_ts,
            "det_ts": det_ts,
            "rec_ts": rec_ts,
            "down_events": down_events,
            "up_events": up_events,
        }

    # Include S3c from s3c_summary.json + s3c_lb.log + s3c_post_load.csv.
    s3c_json = results_dir / "s3c_summary.json"
    if s3c_json.exists():
        s3c = json.loads(s3c_json.read_text(encoding="utf-8"))
        hl = parse_health_log(results_dir / "s3c_lb.log")
        pause_ts = parse_ts(s3c["pause_ts"])
        unpause_ts = parse_ts(s3c["unpause_ts"])
        down_events = [e for e in hl if e["state"] == "DOWN" and e["ts"] >= pause_ts]
        up_events = [e for e in hl if e["state"] == "UP" and e["ts"] >= unpause_ts]
        det_ms = (down_events[0]["ts"] - pause_ts).total_seconds() * 1000.0 if down_events else float("nan")
        rec_ms = (up_events[0]["ts"] - unpause_ts).total_seconds() * 1000.0 if up_events else float("nan")

        post_df = pd.read_csv(results_dir / "s3c_post_load.csv") if (results_dir / "s3c_post_load.csv").exists() else pd.DataFrame()
        failed_post = int((post_df["outcome"] != "ok").sum()) if not post_df.empty else 0
        rows.append(
            {
                "scenario": "S3c",
                "probe_mode": "app (idle=10s)",
                "detection_time_ms": round(det_ms, 1) if pd.notna(det_ms) else None,
                "recovery_time_ms": round(rec_ms, 1) if pd.notna(rec_ms) else None,
                "total_requests": len(post_df),
                "ok_requests": len(post_df) - failed_post,
                "failed_requests": failed_post,
                "max_latency_ms": round(s3c["idle_close_2_s"] * 1000.0, 1),
                "note": (
                    f"active_while_down={s3c['active_while_down']}, "
                    f"idle_close={s3c['idle_close_1_s']}s/{s3c['idle_close_2_s']}s, "
                    f"drain_ok={s3c['drain_after_unpause_ok']}"
                ),
            }
        )

    fdf = pd.DataFrame(rows)
    order = {"S1": 0, "S2": 1, "S3a": 2, "S3b": 3, "S3c": 4, "S4": 5}
    fdf["k"] = fdf["scenario"].map(lambda s: order.get(s, 99))
    fdf = fdf.sort_values("k").drop(columns=["k"]).reset_index(drop=True)
    return fdf, details


def plot_latency_by_mode(grouped: pd.DataFrame) -> None:
    fig, axes = plt.subplots(1, 2, figsize=(11, 4.5))

    w1 = grouped[grouped["workload"] == "W1"]
    x = range(len(w1))
    width = 0.25
    ax = axes[0]
    ax.bar([i - width for i in x], w1["p50_ms_mean"], width, label="p50", color="#2b6cb0")
    ax.bar(x, w1["p95_ms_mean"], width, label="p95", color="#dd6b20")
    ax.bar([i + width for i in x], w1["p99_ms_mean"], width, label="p99", color="#c53030")
    ax.set_xticks(list(x))
    ax.set_xticklabels(w1["mode"])
    ax.set_ylabel("Latency (ms)")
    ax.set_title("W1 (4 KB, 50 ms): Latency by Mode")
    ax.set_ylim(0, max(w1["p99_ms_mean"].max() * 1.22, 62))
    ax.grid(axis="y", linestyle="--", alpha=0.4)
    ax.legend(ncol=3, loc="upper right", fontsize=8.5)

    w3 = grouped[grouped["workload"] == "W3"]
    ax2 = axes[1]
    x3 = range(len(w3))
    errs = w3["p50_ms_std"].fillna(0)
    bars = ax2.bar(x3, w3["p50_ms_mean"], width=0.4, yerr=errs, capsize=4, color=["#2f855a", "#2b6cb0"])
    ax2.set_xticks(list(x3))
    ax2.set_xticklabels(w3["mode"])
    ax2.set_ylabel("p50 Completion Latency (ms)")
    ax2.set_title("W3 (10 MiB Echo): Direct vs Proxy")
    ax2.grid(axis="y", linestyle="--", alpha=0.4)
    for bar, (_, row), err_v in zip(bars, w3.iterrows(), errs):
        ax2.text(
            bar.get_x() + bar.get_width() / 2,
            bar.get_height() + err_v + 0.8,
            f"{row['p50_ms_mean']:.1f} ms\n({row['mib_s_mean']:.0f} MiB/s)",
            ha="center",
            va="bottom",
            fontsize=8.5,
        )
    ax2.set_ylim(0, max((w3["p50_ms_mean"] + errs).max() * 1.28, 10))

    fig.tight_layout()
    fig.savefig(OUT_DIR / "latency_by_mode.png", dpi=150)
    plt.close(fig)


def plot_rr_vs_lc_w2(grouped: pd.DataFrame, raw: dict[tuple[str, str], pd.DataFrame]) -> None:
    fig, axes = plt.subplots(1, 2, figsize=(11, 4.5))

    ax = axes[0]
    for mode, color in [("RR", "#c53030"), ("LC", "#2b6cb0")]:
        df = raw.get((mode, "W2"))
        if df is None or df.empty:
            continue
        ok = df[df["outcome"] == "ok"]["latency_ms"].sort_values().reset_index(drop=True)
        y = (ok.index + 1) / len(ok)
        ax.plot(ok, y, label=f"{mode} (n={len(ok)})", color=color, linewidth=1.8)
    ax.set_xlabel("Completion Latency (ms)")
    ax.set_ylabel("Empirical CDF")
    ax.set_title("W2 (80% 50ms / 20% 2-5s): Latency CDF")
    ax.grid(True, linestyle="--", alpha=0.4)
    ax.legend()

    w2 = grouped[grouped["workload"] == "W2"]
    ax2 = axes[1]
    metrics = ["p50_ms_mean", "p95_ms_mean", "p99_ms_mean"]
    labels = ["p50", "p95", "p99"]
    x = range(len(labels))
    width = 0.32
    rr_row = w2[w2["mode"] == "RR"].iloc[0]
    lc_row = w2[w2["mode"] == "LC"].iloc[0]
    rr_vals = [rr_row[m] for m in metrics]
    lc_vals = [lc_row[m] for m in metrics]
    b1 = ax2.bar([i - width / 2 for i in x], rr_vals, width, label="RR", color="#c53030")
    b2 = ax2.bar([i + width / 2 for i in x], lc_vals, width, label="LC", color="#2b6cb0")
    ax2.set_xticks(list(x))
    ax2.set_xticklabels(labels)
    ax2.set_ylabel("Latency (ms)")
    ax2.set_title("W2 Tail Latency: RR vs LC (mean of {} runs)".format(int(grouped["runs"].max())))
    ax2.grid(axis="y", linestyle="--", alpha=0.4)
    ax2.legend()
    for bars in (b1, b2):
        for b in bars:
            ax2.text(
                b.get_x() + b.get_width() / 2,
                b.get_height(),
                f"{b.get_height():.0f}",
                ha="center",
                va="bottom",
                fontsize=8,
            )

    fig.tight_layout()
    fig.savefig(OUT_DIR / "rr_vs_lc_w2_tail.png", dpi=150)
    plt.close(fig)


def plot_connections_per_backend(bsum: pd.DataFrame) -> None:
    fig, axes = plt.subplots(1, 2, figsize=(11, 4.5))
    backends = ["backend-1", "backend-2", "backend-3", "backend-4"]

    # Left: 400 sequential RR check + W1 concurrent RR vs LC
    ax = axes[0]
    seq_path = RESULTS_DIR / "matrix_RR_W1_seq400.csv"
    seq_counts = [0, 0, 0, 0]
    if seq_path.exists():
        sdf = pd.read_csv(seq_path)
        vc = sdf[sdf["outcome"] == "ok"]["backend_id"].value_counts()
        seq_counts = [int(vc.get(b, 0)) for b in backends]

    def get_means(mode: str, workload: str) -> list[float]:
        sub = bsum[(bsum["mode"] == mode) & (bsum["workload"] == workload)]
        m = dict(zip(sub["backend_id"], sub["mean"]))
        return [float(m.get(b, 0.0)) for b in backends]

    x = range(len(backends))
    width = 0.25
    ax.bar([i - width for i in x], seq_counts, width, label="RR seq (n=400)", color="#2f855a")
    ax.bar(x, get_means("RR", "W1"), width, label="RR W1 c=16 (mean)", color="#c53030")
    ax.bar([i + width for i in x], get_means("LC", "W1"), width, label="LC W1 c=16 (mean)", color="#2b6cb0")
    ax.set_xticks(list(x))
    ax.set_xticklabels(backends)
    ax.set_ylabel("Requests Served")
    ax.set_title("W1 Distribution per Backend")
    ax.set_ylim(0, 125)
    ax.grid(axis="y", linestyle="--", alpha=0.4)
    ax.legend(fontsize=8.5, loc="upper right")

    # Right: W2 distribution RR vs LC
    ax2 = axes[1]
    width2 = 0.32
    ax2.bar([i - width2 / 2 for i in x], get_means("RR", "W2"), width2, label="RR W2 c=20 (mean)", color="#c53030")
    ax2.bar([i + width2 / 2 for i in x], get_means("LC", "W2"), width2, label="LC W2 c=20 (mean)", color="#2b6cb0")
    ax2.set_xticks(list(x))
    ax2.set_xticklabels(backends)
    ax2.set_ylabel("Requests Served")
    ax2.set_title("W2 Distribution per Backend (n=120/run)")
    ax2.set_ylim(0, 54)
    ax2.grid(axis="y", linestyle="--", alpha=0.4)
    ax2.legend(fontsize=8.5, loc="upper left")

    fig.tight_layout()
    fig.savefig(OUT_DIR / "connections_per_backend.png", dpi=150)
    plt.close(fig)


def plot_failure_timelines(details: dict[str, dict]) -> None:
    order = [("s1", "S1: docker kill + start (app)"),
             ("s2", "S2: network disconnect + reconnect (app)"),
             ("s3a", "S3a: docker pause + unpause (app)"),
             ("s3b", "S3b: docker pause control (tcp_connect)"),
             ("s4", "S4: all backends killed, backend-1 restarted alone (fail closed)")]
    fig, axes = plt.subplots(len(order), 1, figsize=(10.5, 11.5), sharex=False)

    for ax, (sc, title) in zip(axes, order):
        d = details.get(sc)
        if not d or d["df"].empty:
            ax.set_title(f"{title} (no data)")
            continue
        df = d["df"].copy()
        df["t"] = pd.to_datetime(df["start_time_utc"], utc=True)
        t0 = df["t"].min()
        df["sec"] = (df["t"] - t0).dt.total_seconds()

        ok = df[df["outcome"] == "ok"]
        err = df[df["outcome"] != "ok"]
        ax.scatter(ok["sec"], ok["latency_ms"], s=14, alpha=0.75, color="#2b6cb0", label="ok")
        if not err.empty:
            ax.scatter(err["sec"], err["latency_ms"], s=26, marker="x", color="#c53030", label="error")

        def vline(ts: pd.Timestamp | None, color: str, ls: str, label: str) -> None:
            if ts is None:
                return
            sec = (ts - t0).total_seconds()
            ax.axvline(sec, color=color, linestyle=ls, linewidth=1.4, label=label)

        vline(d["inject_ts"], "#d69e2e", "--", "fault cmd")
        vline(d["det_ts"], "#c53030", ":", "LB DOWN")
        vline(d["recover_ts"], "#38a169", "--", "recover cmd")
        vline(d["rec_ts"], "#2f855a", ":", "LB UP")

        ax.set_title(title, fontsize=10)
        ax.set_ylabel("Latency (ms)", fontsize=9)
        ax.set_ylim(-df["latency_ms"].max() * 0.04, df["latency_ms"].max() * 1.24)
        ax.grid(True, linestyle="--", alpha=0.35)
        ax.legend(loc="upper right", ncol=6, fontsize=7.5, framealpha=0.9)

    axes[-1].set_xlabel("Elapsed Time (s)")
    fig.tight_layout()
    fig.savefig(OUT_DIR / "failure_timelines.png", dpi=150)
    plt.close(fig)


def df_to_markdown(df: pd.DataFrame) -> str:
    cols = list(df.columns)
    lines = [
        "| " + " | ".join(cols) + " |",
        "| " + " | ".join("---" for _ in cols) + " |",
    ]
    for _, row in df.iterrows():
        vals = ["" if pd.isna(row[c]) else str(row[c]) for c in cols]
        lines.append("| " + " | ".join(vals) + " |")
    return "\n".join(lines)


def write_summary_md(grouped: pd.DataFrame, fdf: pd.DataFrame, leak_df: pd.DataFrame, cv_df: pd.DataFrame) -> None:
    lines = ["# Experiment Summary Tables\n"]
    runs = int(grouped["runs"].max()) if not grouped.empty else 0
    lines.append(f"## Performance Matrix (Mean of {runs} Repeats)\n")
    lines.append(df_to_markdown(grouped.round(3)))
    if not cv_df.empty:
        lines.append("\n\n## Per-Backend Distribution (Coefficient of Variation of Request Counts)\n")
        lines.append(df_to_markdown(cv_df))
    lines.append("\n\n## Failure Injection Scenarios (Single RR Run; Means over Repeats in experiments_extra.md)\n")
    lines.append(df_to_markdown(fdf))
    if not leak_df.empty:
        lines.append("\n\n## File Descriptor Leak Check\n")
        lines.append(df_to_markdown(leak_df))
    lines.append("")
    (OUT_DIR / "summary.md").write_text("\n".join(lines), encoding="utf-8")


def main() -> None:
    OUT_DIR.mkdir(parents=True, exist_ok=True)
    grouped, bsum, raw = analyze_matrix()
    # Prefer the first repeated RR run (scripts/run_failure_repeats.sh); fall back to results/.
    fail_dir = RESULTS_DIR / "failures" / "rr_r1"
    fdf, fdetails = analyze_failures(fail_dir if fail_dir.exists() else RESULTS_DIR)

    grouped.round(3).to_csv(OUT_DIR / "matrix_summary.csv", index=False)
    cv_df = pd.DataFrame()
    if not bsum.empty:
        bsum.round(2).to_csv(OUT_DIR / "backend_counts.csv", index=False)
        # Coefficient of variation of per-backend request counts (planned Table 2).
        cv_df = (
            bsum.groupby(["mode", "workload"])["mean"]
            .agg(lambda x: 100.0 * x.std(ddof=0) / x.mean())
            .rename("count_cv_pct")
            .round(2)
            .reset_index()
        )
        cv_df.to_csv(OUT_DIR / "distribution_cv.csv", index=False)
    fdf.to_csv(OUT_DIR / "failure_summary.csv", index=False)

    leak_src = RESULTS_DIR / "leak_check.csv"
    leak_df = pd.read_csv(leak_src) if leak_src.exists() else pd.DataFrame()
    if leak_src.exists():
        shutil.copy2(leak_src, OUT_DIR / "leak_check.csv")

    if not grouped.empty:
        plot_latency_by_mode(grouped)
        if ("RR", "W2") in raw and ("LC", "W2") in raw:
            plot_rr_vs_lc_w2(grouped, raw)
    if not bsum.empty:
        plot_connections_per_backend(bsum)
    if not fdf.empty:
        plot_failure_timelines(fdetails)

    write_summary_md(grouped, fdf, leak_df, cv_df)

    print("=== MATRIX SUMMARY ===")
    print(grouped.round(3).to_string(index=False))
    print("\n=== FAILURE SUMMARY ===")
    print(fdf.to_string(index=False))
    if not leak_df.empty:
        print("\n=== LEAK CHECK ===")
        print(leak_df.to_string(index=False))


if __name__ == "__main__":
    main()
