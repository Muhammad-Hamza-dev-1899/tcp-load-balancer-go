#!/usr/bin/env bash
# Payload-size experiments (approved objective O1 and traffic types):
#   1. W3 echo with SHA-256 check at 1 KiB, 64 KiB, 1 MiB and 10 MiB,
#      direct (D0) vs one-backend proxy (P1).
#   2. W1 request-response with 1 KiB, 16 KiB and 64 KiB replies through RR.
# REPEATS runs of each (default 5). Raw output: results/sizes/.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"
cd "$REPO_ROOT"

source "${SCRIPT_DIR}/common.sh"

OUT="results/sizes"
mkdir -p "$OUT"
trap restore_cluster EXIT INT TERM
REPEATS="${REPEATS:-5}"

run_case() {
  # run_case <mode> <workload> <bytes> <requests> <concurrency> <run>
  local mode="$1" wl="$2" bytes="$3" reqs="$4" conc="$5" r="$6"
  local tag="size_${mode}_${wl}_b${bytes}_r${r}" target="172.30.0.10:8080" cfg
  case "$mode" in
    D0) target="172.30.0.11:8091"; restore_cluster ;;
    P1) cfg="/etc/lb/lb.p1.yaml" ;;
    RR) cfg="/etc/lb/lb.yaml" ;;
  esac
  [[ "$mode" != "D0" ]] && start_stack_with_config "$cfg"
  echo ">>> ${tag}"
  run_loadgen_docker -mode "$mode" -workload "$wl" -target "$target" -bytes "$bytes" \
    -concurrency "$conc" -requests "$reqs" -seed 42 -out "/${OUT}/${tag}.csv" | tee "${OUT}/${tag}.txt"
}

for r in $(seq 1 "$REPEATS"); do
  for b in 1024 65536 1048576 10485760; do
    reqs=40; [[ "$b" -ge 1048576 ]] && reqs=16
    run_case D0 W3 "$b" "$reqs" 2 "$r"
    run_case P1 W3 "$b" "$reqs" 2 "$r"
  done
  for b in 1024 16384 65536; do
    run_case RR W1 "$b" 400 16 "$r"
  done
done
