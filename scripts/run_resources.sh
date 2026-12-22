#!/usr/bin/env bash
# LB CPU and memory (approved metric "Resource use", docker stats sampling):
# idle baseline, W1 at 100 concurrent clients, and W3 10 MiB echoes.
# Raw output: results/resources.csv (one row per docker stats sample).
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"
cd "$REPO_ROOT"

source "${SCRIPT_DIR}/common.sh"

mkdir -p results
trap restore_cluster EXIT INT TERM
CSV="results/resources.csv"

sample_until() {
  # sample_until <phase> <pid-or-seconds>
  local phase="$1" until="$2" end
  if [[ "$until" =~ ^[0-9]+s$ ]]; then
    end=$(( $(date +%s) + ${until%s} ))
    while (( $(date +%s) < end )); do sample "$phase"; done
  else
    while kill -0 "$until" 2>/dev/null; do sample "$phase"; done
  fi
}

sample() {
  local line
  line="$(docker stats --no-stream --format '{{.CPUPerc}},{{.MemUsage}}' lb)"
  printf '%s,%s,%s\n' "$(utc_ms)" "$1" "$line" | tee -a "$CSV"
}

start_stack_with_config "/etc/lb/lb.yaml"
printf 'timestamp_utc,phase,cpu_pct,mem_usage\n' > "$CSV"
sleep 1
sample_until idle 8s

run_loadgen_docker -mode RR -workload W1 -target 172.30.0.10:8080 -concurrency 100 -duration 20s -out /results/resources_w1.csv > results/resources_w1.txt &
p=$!
sleep 1
sample_until w1_c100 "$p"
wait "$p"

run_loadgen_docker -mode RR -workload W3 -target 172.30.0.10:8080 -concurrency 4 -duration 20s -out /results/resources_w3.csv > results/resources_w3.txt &
p=$!
sleep 1
sample_until w3_c4 "$p"
wait "$p"

sleep 2
sample_until idle_after 6s
cat results/resources_w1.txt results/resources_w3.txt
