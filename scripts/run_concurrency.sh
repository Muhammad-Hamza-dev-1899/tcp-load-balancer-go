#!/usr/bin/env bash
# Concurrency experiments from the approved scope (Submission 1, S1 and objective O2):
#   1. Sweep: D0 / P1 / RR / LC on W1 at 25, 50 and 100 concurrent clients
#      (400 requests per run, REPEATS repetitions, default 5).
#   2. Hold: 100 clients connect at the same instant and stay open for 3 s
#      while /status and the LB's /proc/1/fd are sampled (RR and LC).
# Raw output goes to results/ (git-ignored); summarise with
#   python3 scripts/analyze_concurrency.py
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"
cd "$REPO_ROOT"

source "${SCRIPT_DIR}/common.sh"

mkdir -p results
trap restore_cluster EXIT INT TERM

REPEATS="${REPEATS:-5}"
LEVELS="${LEVELS:-25 50 100}"

run_sweep_case() {
  local mode="$1" lb_cfg="$2" target="$3" conc="$4" run_idx="$5"
  local base="conc_${mode}_c${conc}_r${run_idx}"
  echo ">>> sweep mode=${mode} conc=${conc} run=${run_idx}/${REPEATS}"
  if [[ "$lb_cfg" != "NONE" ]]; then
    start_stack_with_config "$lb_cfg"
  else
    restore_cluster
  fi
  run_loadgen_docker \
    -mode "$mode" -workload W1 -target "$target" \
    -concurrency "$conc" -requests 400 -seed 42 \
    -out "/results/${base}.csv" | tee "results/${base}.txt"
}

for r in $(seq 1 "$REPEATS"); do
  for c in $LEVELS; do
    run_sweep_case "D0" "NONE"               "172.30.0.11:8091" "$c" "$r"
    run_sweep_case "P1" "/etc/lb/lb.p1.yaml" "172.30.0.10:8080" "$c" "$r"
    run_sweep_case "RR" "/etc/lb/lb.yaml"    "172.30.0.10:8080" "$c" "$r"
    run_sweep_case "LC" "/etc/lb/lb.lc.yaml" "172.30.0.10:8080" "$c" "$r"
  done
done

for mode in RR LC; do
  cfg="/etc/lb/lb.yaml"
  [[ "$mode" == "LC" ]] && cfg="/etc/lb/lb.lc.yaml"
  echo ">>> hold100 mode=${mode}"
  start_stack_with_config "$cfg"
  sleep 1
  python3 "${SCRIPT_DIR}/hold100_helper.py" "$mode" \
    "results/hold100_${mode}.csv" "results/hold100_${mode}.json" 100 3000 4096
  docker logs lb > "results/hold100_${mode}_lb.log" 2>&1
done
