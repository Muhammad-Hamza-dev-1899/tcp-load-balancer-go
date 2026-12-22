#!/usr/bin/env python3
"""Summarise the experiments added to close the approved evaluation plan.

Inputs (from the run_*.sh scripts, all under results/):
  failures/<rr|lc>_r<N>/   repeated failure scenarios       (run_failure_repeats.sh)
  changed/                 W2 timeline + slow backend-4     (run_changed_load.sh)
  sizes/                   payload sizes 1 KiB-10 MiB       (run_sizes.sh)
  resources.csv            LB CPU / memory                  (run_resources.sh)

Outputs (docs/results/):
  failures_repeats.csv, changed_load.csv, payload_sizes.csv, resources.csv,
  experiments_extra.md, failure_detection_recovery.png, w2_active_timeline.png,
  slow_backend.png, payload_sizes.png
"""

from __future__ import annotations

import glob
import re
from pathlib import Path

import matplotlib

matplotlib.use("Agg")
import matplotlib.pyplot as plt
import pandas as pd

from analyze import analyze_failures, df_to_markdown

RESULTS_DIR = Path("results")
OUT_DIR = Path("docs/results")
COLORS = {"RR": "#2b6cb0", "LC": "#dd6b20", "D0": "#2f855a", "P1": "#718096"}
BACKEND_COLORS = ["#2b6cb0", "#38a169", "#d69e2e", "#c53030"]


def pct(s: pd.Series, q: float) -> float:
    return float(s.quantile(q)) if len(s) else float("nan")


# --------------------------------------------------------------------------- failures
def failures() -> pd.DataFrame:
    frames = []
    for d in sorted(glob.glob(str(RESULTS_DIR / "failures" / "*_r*"))):
        algo, run = Path(d).name.split("_")
        fdf, _ = analyze_failures(Path(d))
        if fdf.empty:
            continue
        fdf.insert(0, "algo", algo.upper())
        fdf.insert(1, "run", run)
        frames.append(fdf)
    if not frames:
        return pd.DataFrame()
    runs = pd.concat(frames, ignore_index=True)
    runs.to_csv(OUT_DIR / "failures_runs.csv", index=False)
    runs["success_pct"] = 100.0 * runs["ok_requests"] / runs["total_requests"].where(runs["total_requests"] > 0)
    g = (
        runs.groupby(["scenario", "algo"], sort=False)
        .agg(
            runs=("run", "count"),
            detection_ms_mean=("detection_time_ms", "mean"),
            detection_ms_std=("detection_time_ms", "std"),
            detection_ms_max=("detection_time_ms", "max"),
            recovery_ms_mean=("recovery_time_ms", "mean"),
            recovery_ms_std=("recovery_time_ms", "std"),
            total_requests=("total_requests", "sum"),
            ok_requests=("ok_requests", "sum"),
            failed_requests=("failed_requests", "sum"),
            success_pct_mean=("success_pct", "mean"),
            max_latency_ms=("max_latency_ms", "max"),
            served_by_down_backend=("served_by_down_backend", lambda x: x.sum(min_count=1)),
        )
        .reset_index()
    )
    order = {"S1": 0, "S2": 1, "S3a": 2, "S3b": 3, "S3c": 4, "S4": 5}
    g["k"] = g["scenario"].map(order)
    g = g.sort_values(["k", "algo"], ascending=[True, False]).drop(columns="k").reset_index(drop=True)
    return g.round(1)


def plot_failures(g: pd.DataFrame) -> None:
    d = g[g["scenario"].isin(["S1", "S2", "S3a", "S3c", "S4"])]
    scen = list(dict.fromkeys(d["scenario"]))
    fig, axes = plt.subplots(1, 2, figsize=(11, 4.3))
    width = 0.38
    for ax, col, title in [
        (axes[0], "detection_ms", "Failure Detection Time (fault -> LB DOWN)"),
        (axes[1], "recovery_ms", "Recovery Time (restart -> LB UP)"),
    ]:
        for j, algo in enumerate(["RR", "LC"]):
            sub = d[d["algo"] == algo].set_index("scenario").reindex(scen)
            xs = [i + (j - 0.5) * width for i in range(len(scen))]
            ax.bar(xs, sub[f"{col}_mean"], width, yerr=sub[f"{col}_std"].fillna(0), capsize=3,
                   color=COLORS[algo], label=algo)
        ax.set_xticks(range(len(scen)))
        ax.set_xticklabels(scen)
        ax.set_ylabel("ms (mean ± std)")
        ax.set_title(title, fontsize=10.5)
        ax.grid(axis="y", linestyle="--", alpha=0.4)
        ax.legend(fontsize=8.5)
    axes[0].axhline(1800, color="#c53030", linestyle=":", linewidth=1)
    axes[0].text(len(scen) - 0.5, 1830, "1.8 s bound", ha="right", fontsize=8, color="#c53030")
    fig.tight_layout()
    fig.savefig(OUT_DIR / "failure_detection_recovery.png", dpi=150)
    plt.close(fig)


# ------------------------------------------------------------------------ changed load
def load_csv(path: str) -> pd.DataFrame:
    df = pd.read_csv(path)
    df["start_dt"] = pd.to_datetime(df["start_time_utc"], utc=True)
    return df


def run_stats(df: pd.DataFrame) -> dict:
    ok = df[df["outcome"] == "ok"]
    end = (df["start_dt"] + pd.to_timedelta(df["latency_ms"], unit="ms")).max()
    elapsed = max((end - df["start_dt"].min()).total_seconds(), 1e-6)
    counts = ok["backend_id"].value_counts()
    return {
        "total": len(df),
        "ok": len(ok),
        "rps": len(ok) / elapsed,
        "mean_ms": ok["latency_ms"].mean(),
        "p50_ms": pct(ok["latency_ms"], 0.50),
        "p95_ms": pct(ok["latency_ms"], 0.95),
        "p99_ms": pct(ok["latency_ms"], 0.99),
        **{f"n_{b}": int(counts.get(b, 0)) for b in ["backend-1", "backend-2", "backend-3", "backend-4"]},
    }


def timeline_stats(path: str) -> dict:
    """Spread of active connections across backends, averaged over samples with load."""
    st = pd.read_csv(path)
    piv = st.pivot_table(index="t_s", columns="backend", values="active", aggfunc="first")
    piv = piv[piv.sum(axis=1) > 0]
    if piv.empty:
        return {"active_spread_mean": float("nan"), "active_max_any": float("nan")}
    return {
        "active_spread_mean": float((piv.max(axis=1) - piv.min(axis=1)).mean()),
        "active_max_any": float(piv.max(axis=1).max()),
    }


def changed_load() -> pd.DataFrame:
    rows = []
    for f in sorted(glob.glob(str(RESULTS_DIR / "changed" / "*_r*.csv"))):
        name = Path(f).stem
        if name.endswith("_status"):
            continue
        kind, mode, run = name.split("_")
        row = {"experiment": "W2 equal backends" if kind == "w2" else "W1, backend-4 +200 ms",
               "mode": mode, "run": run, **run_stats(load_csv(f))}
        sp = Path(f).with_name(f"{name}_status.csv")
        if sp.exists():
            row.update(timeline_stats(str(sp)))
        rows.append(row)
    runs = pd.DataFrame(rows)
    if runs.empty:
        return runs
    num = [c for c in runs.columns if c not in ("experiment", "mode", "run")]
    g = runs.groupby(["experiment", "mode"], sort=False)[num].mean()
    g["runs"] = runs.groupby(["experiment", "mode"], sort=False)["run"].count()
    g["p95_ms_std"] = runs.groupby(["experiment", "mode"], sort=False)["p95_ms"].std()
    g = g.reset_index()
    tot = g[["n_backend-1", "n_backend-2", "n_backend-3", "n_backend-4"]].sum(axis=1)
    g["backend4_share_pct"] = 100.0 * g["n_backend-4"] / tot
    cols = ["experiment", "mode", "runs", "total", "ok", "rps", "mean_ms", "p50_ms", "p95_ms", "p95_ms_std", "p99_ms",
            "n_backend-1", "n_backend-2", "n_backend-3", "n_backend-4", "backend4_share_pct",
            "active_spread_mean", "active_max_any"]
    return g[[c for c in cols if c in g.columns]].round(2)


def plot_w2_timeline() -> None:
    fig, axes = plt.subplots(2, 1, figsize=(10.5, 6.2), sharex=True, sharey=True)
    for ax, mode in zip(axes, ["RR", "LC"]):
        p = RESULTS_DIR / "changed" / f"w2_{mode}_r1_status.csv"
        if not p.exists():
            ax.set_title(f"W2 {mode} (no data)")
            continue
        st = pd.read_csv(p)
        for i, (addr, sub) in enumerate(st.groupby("backend")):
            ax.step(sub["t_s"], sub["active"], where="post", color=BACKEND_COLORS[i % 4],
                    label=f"backend-{i + 1} ({addr})", linewidth=1.5)
        stats = timeline_stats(str(p))
        ax.set_title(f"W2 under {mode}: active connections per backend "
                     f"(mean max-min spread = {stats['active_spread_mean']:.2f})", fontsize=10)
        ax.set_ylabel("Active connections")
        ax.grid(linestyle="--", alpha=0.35)
        ax.legend(fontsize=7.5, ncol=4, loc="upper right")
    axes[-1].set_xlabel("Time since load start (s), /status sampled every 200 ms")
    fig.tight_layout()
    fig.savefig(OUT_DIR / "w2_active_timeline.png", dpi=150)
    plt.close(fig)


def plot_slow(g: pd.DataFrame) -> None:
    d = g[g["experiment"].str.startswith("W1, backend-4")].set_index("mode")
    if d.empty:
        return
    fig, axes = plt.subplots(1, 2, figsize=(11, 4.3))
    backends = ["backend-1", "backend-2", "backend-3", "backend-4"]
    width = 0.38
    for j, mode in enumerate(["RR", "LC"]):
        if mode not in d.index:
            continue
        xs = [i + (j - 0.5) * width for i in range(4)]
        axes[0].bar(xs, [d.loc[mode, f"n_{b}"] for b in backends], width, color=COLORS[mode], label=mode)
    axes[0].set_xticks(range(4))
    axes[0].set_xticklabels(["backend-1", "backend-2", "backend-3", "backend-4\n(+200 ms)"])
    axes[0].set_ylabel("Requests served (mean per 400-request run)")
    axes[0].set_title("Where requests went with one slow backend", fontsize=10.5)
    metrics = ["mean_ms", "p50_ms", "p95_ms", "p99_ms"]
    for j, mode in enumerate(["RR", "LC"]):
        if mode not in d.index:
            continue
        xs = [i + (j - 0.5) * width for i in range(len(metrics))]
        axes[1].bar(xs, [d.loc[mode, m] for m in metrics], width, color=COLORS[mode], label=mode)
    axes[1].set_xticks(range(len(metrics)))
    axes[1].set_xticklabels(["mean", "p50", "p95", "p99"])
    axes[1].set_ylabel("Completion latency (ms)")
    axes[1].set_title("Latency with one slow backend (W1, 20 clients)", fontsize=10.5)
    for ax in axes:
        ax.grid(axis="y", linestyle="--", alpha=0.4)
        ax.legend(fontsize=8.5)
    fig.tight_layout()
    fig.savefig(OUT_DIR / "slow_backend.png", dpi=150)
    plt.close(fig)


# ------------------------------------------------------------------------------ sizes
def sizes() -> pd.DataFrame:
    rows = []
    for f in sorted(glob.glob(str(RESULTS_DIR / "sizes" / "size_*_r*.csv"))):
        _, mode, wl, b, run = Path(f).stem.split("_")
        df = load_csv(f)
        st = run_stats(df)
        bad = df[df["outcome"] != "ok"]
        total_bytes = df["bytes_sent"].sum() + df["bytes_recv"].sum()
        end = (df["start_dt"] + pd.to_timedelta(df["latency_ms"], unit="ms")).max()
        elapsed = max((end - df["start_dt"].min()).total_seconds(), 1e-6)
        rows.append({"mode": mode, "workload": wl, "bytes": int(b[1:]), "run": run,
                     "total": st["total"], "ok": st["ok"],
                     "sha_mismatch": int(bad["error"].astype(str).str.contains("sha256").sum()),
                     "p50_ms": st["p50_ms"], "p99_ms": st["p99_ms"],
                     "mib_s": total_bytes / (1024 * 1024) / elapsed})
    runs = pd.DataFrame(rows)
    if runs.empty:
        return runs
    g = (
        runs.groupby(["workload", "bytes", "mode"])
        .agg(runs=("run", "count"), total_requests=("total", "sum"), ok_requests=("ok", "sum"),
             sha_mismatch=("sha_mismatch", "sum"), p50_ms=("p50_ms", "mean"), p99_ms=("p99_ms", "mean"),
             mib_s=("mib_s", "mean"))
        .reset_index()
        .sort_values(["workload", "bytes", "mode"], ascending=[False, True, True])
    )
    return g.round(3)


def plot_sizes(g: pd.DataFrame) -> None:
    w3 = g[g["workload"] == "W3"]
    if w3.empty:
        return
    fig, axes = plt.subplots(1, 2, figsize=(11, 4.3))
    for mode in ["D0", "P1"]:
        d = w3[w3["mode"] == mode]
        axes[0].plot(d["bytes"], d["p50_ms"], marker="o", color=COLORS[mode], label=mode)
        axes[1].plot(d["bytes"], d["mib_s"], marker="o", color=COLORS[mode], label=mode)
    labels = {1024: "1 KiB", 65536: "64 KiB", 1048576: "1 MiB", 10485760: "10 MiB"}
    for ax in axes:
        ax.set_xscale("log")
        ax.set_xticks(list(labels))
        ax.set_xticklabels(list(labels.values()))
        ax.set_xlabel("Echo payload size (SHA-256 verified)")
        ax.grid(linestyle="--", alpha=0.4)
        ax.legend(fontsize=8.5)
    axes[0].set_yscale("log")
    axes[0].set_ylabel("p50 completion latency (ms, log)")
    axes[0].set_title("W3 echo latency: direct (D0) vs proxy (P1)", fontsize=10.5)
    axes[1].set_ylabel("Throughput (MiB/s, both directions)")
    axes[1].set_title("W3 echo throughput by payload size", fontsize=10.5)
    fig.tight_layout()
    fig.savefig(OUT_DIR / "payload_sizes.png", dpi=150)
    plt.close(fig)


# -------------------------------------------------------------------------- resources
UNITS = {"B": 1 / 2**20, "KiB": 1 / 1024, "MiB": 1.0, "GiB": 1024.0, "kB": 1e3 / 2**20, "MB": 1e6 / 2**20}


def to_mib(s: str) -> float:
    m = re.match(r"([\d.]+)\s*([A-Za-z]+)", s.strip())
    return float(m.group(1)) * UNITS.get(m.group(2), float("nan")) if m else float("nan")


def resources() -> pd.DataFrame:
    p = RESULTS_DIR / "resources.csv"
    if not p.exists():
        return pd.DataFrame()
    df = pd.read_csv(p)
    df["cpu"] = df["cpu_pct"].str.rstrip("%").astype(float)
    df["mem_mib"] = df["mem_usage"].str.split("/").str[0].map(to_mib)
    order = ["idle", "w1_c100", "w3_c4", "idle_after"]
    g = (
        df.groupby("phase")
        .agg(samples=("cpu", "count"), cpu_pct_mean=("cpu", "mean"), cpu_pct_max=("cpu", "max"),
             mem_mib_mean=("mem_mib", "mean"), mem_mib_max=("mem_mib", "max"))
        .reindex(order)
        .dropna(how="all")
        .reset_index()
    )
    labels = {"idle": "idle (4 backends UP, probing)", "w1_c100": "W1, 100 concurrent clients",
              "w3_c4": "W3 10 MiB echo, 4 streams", "idle_after": "idle after load"}
    g["phase"] = g["phase"].map(labels)
    return g.round(2)


def main() -> None:
    OUT_DIR.mkdir(parents=True, exist_ok=True)
    lines = ["# Additional Experiments (Approved Evaluation Plan)\n"]

    fg = failures()
    if not fg.empty:
        fg.to_csv(OUT_DIR / "failures_repeats.csv", index=False)
        plot_failures(fg)
        lines += ["## Failure Scenarios Repeated under RR and LC\n", df_to_markdown(fg), ""]
        print(fg.to_string(index=False))

    cg = changed_load()
    if not cg.empty:
        cg.to_csv(OUT_DIR / "changed_load.csv", index=False)
        plot_w2_timeline()
        plot_slow(cg)
        lines += ["\n## Changed Load: W2 Timeline and One Slow Backend\n", df_to_markdown(cg), ""]
        print(cg.to_string(index=False))

    sg = sizes()
    if not sg.empty:
        sg.to_csv(OUT_DIR / "payload_sizes.csv", index=False)
        plot_sizes(sg)
        lines += ["\n## Payload Sizes 1 KiB to 10 MiB\n", df_to_markdown(sg), ""]
        print(sg.to_string(index=False))

    rg = resources()
    if not rg.empty:
        rg.to_csv(OUT_DIR / "resources.csv", index=False)
        lines += ["\n## LB Resource Use (docker stats)\n", df_to_markdown(rg), ""]
        print(rg.to_string(index=False))

    (OUT_DIR / "experiments_extra.md").write_text("\n".join(lines), encoding="utf-8")


if __name__ == "__main__":
    main()
