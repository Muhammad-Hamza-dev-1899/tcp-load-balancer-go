#!/usr/bin/env bash
# Run the performance matrix across modes and workloads (REPEATS repetitions each, default 5 as in the approved plan).
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"
cd "$REPO_ROOT"

source "${SCRIPT_DIR}/common.sh"

mkdir -p results
trap restore_cluster EXIT INT TERM

REPEATS="${REPEATS:-5}"

run_case() {
  local mode="$1"
  local workload="$2"
  local lb_cfg="$3"
  local target="$4"
  local conc="$5"
  local reqs="$6"
  local run_idx="$7"

  local csv_name="matrix_${mode}_${workload}_r${run_idx}.csv"
  local sum_name="results/matrix_${mode}_${workload}_r${run_idx}.txt"
  echo ">>> Running mode=${mode} workload=${workload} run=${run_idx}/${REPEATS} target=${target} conc=${conc} reqs=${reqs}"

  if [[ "$lb_cfg" != "NONE" ]]; then
    start_stack_with_config "$lb_cfg"
  else
    restore_cluster
  fi

  run_loadgen_docker \
    -mode "$mode" \
    -workload "$workload" \
    -target "$target" \
    -concurrency "$conc" \
    -requests "$reqs" \
    -seed 42 \
    -out "/results/${csv_name}" | tee "$sum_name"
}

for r in $(seq 1 "$REPEATS"); do
  # W1: 4 KB, 50 ms across D0, P1, RR, LC
  run_case "D0" "W1" "NONE"             "172.30.0.11:8091" 16 400 "$r"
  run_case "P1" "W1" "/etc/lb/lb.p1.yaml" "172.30.0.10:8080" 16 400 "$r"
  run_case "RR" "W1" "/etc/lb/lb.yaml"    "172.30.0.10:8080" 16 400 "$r"
  run_case "LC" "W1" "/etc/lb/lb.lc.yaml" "172.30.0.10:8080" 16 400 "$r"

  # W2: 80% 50ms / 20% 2-5s tail latency comparison (same seed=42)
  run_case "RR" "W2" "/etc/lb/lb.yaml"    "172.30.0.10:8080" 20 120 "$r"
  run_case "LC" "W2" "/etc/lb/lb.lc.yaml" "172.30.0.10:8080" 20 120 "$r"

  # W3: 10 MB random echo with SHA-256 verification
  run_case "D0" "W3" "NONE"             "172.30.0.11:8091" 2 8 "$r"
  run_case "P1" "W3" "/etc/lb/lb.p1.yaml" "172.30.0.10:8080" 2 8 "$r"
done

# Sequential 400-request RR split check (F3 verification).
start_stack_with_config "/etc/lb/lb.yaml"
run_loadgen_docker -mode RR -workload W1 -target 172.30.0.10:8080 -concurrency 1 -requests 400 -out /results/matrix_RR_W1_seq400.csv | tee results/matrix_RR_W1_seq400.txt
