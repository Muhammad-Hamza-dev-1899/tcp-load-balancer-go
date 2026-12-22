#!/usr/bin/env bash
# Changed-load experiments (approved scenario S2):
#   1. W2 (80% 50 ms / 20% 2-5 s) under RR and LC with /status polled every
#      200 ms, giving active connections per backend over time (Figure C).
#   2. backend-4 made slower by +200 ms per request; W1 under RR and LC.
# REPEATS runs of each (default 5). Raw output: results/changed/.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"
cd "$REPO_ROOT"

source "${SCRIPT_DIR}/common.sh"

OUT="results/changed"
mkdir -p "$OUT"
REPEATS="${REPEATS:-5}"
SLOW_DELAY="${SLOW_DELAY:-200ms}"

restore_fast_backend4() {
  unset B4_EXTRA_DELAY
  docker compose -f "$COMPOSE_FILE" up -d --force-recreate --no-deps backend-4 >/dev/null 2>&1 || true
  restore_cluster
}
trap restore_fast_backend4 EXIT INT TERM

run_polled() {
  # run_polled <tag> <poll_seconds> <loadgen args...>
  local tag="$1" poll_s="$2"
  shift 2
  python3 "${SCRIPT_DIR}/status_poller.py" "${OUT}/${tag}_status.csv" 0.2 "$poll_s" "$tag" &
  local poller=$!
  sleep 0.3
  run_loadgen_docker "$@" -out "/${OUT}/${tag}.csv" | tee "${OUT}/${tag}.txt"
  wait "$poller" || true
}

# --- 1. W2 timeline, all backends equal --------------------------------------
for r in $(seq 1 "$REPEATS"); do
  for mode in RR LC; do
    cfg="/etc/lb/lb.yaml"; [[ "$mode" == "LC" ]] && cfg="/etc/lb/lb.lc.yaml"
    echo ">>> W2 timeline mode=${mode} run=${r}"
    start_stack_with_config "$cfg"
    run_polled "w2_${mode}_r${r}" 9 -mode "$mode" -workload W2 -target 172.30.0.10:8080 -concurrency 20 -requests 120 -seed 42
  done
done

# --- 2. One slow backend (+SLOW_DELAY on backend-4) --------------------------
# Exported so every compose call in this block keeps backend-4 slow.
export B4_EXTRA_DELAY="$SLOW_DELAY"
docker compose -f "$COMPOSE_FILE" up -d --force-recreate --no-deps backend-4 >/dev/null
for r in $(seq 1 "$REPEATS"); do
  for mode in RR LC; do
    cfg="/etc/lb/lb.yaml"; [[ "$mode" == "LC" ]] && cfg="/etc/lb/lb.lc.yaml"
    echo ">>> slow backend-4 (+${SLOW_DELAY}) mode=${mode} run=${r}"
    start_stack_with_config "$cfg"
    run_polled "slow_${mode}_r${r}" 6 -mode "$mode" -workload W1 -target 172.30.0.10:8080 -concurrency 20 -requests 400 -seed 42
  done
done
docker logs backend-4 2>&1 | tail -3 > "${OUT}/slow_backend4_tail.log"
