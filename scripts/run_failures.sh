#!/usr/bin/env bash
# Run failure scenarios S1, S2, S3a, S3b, S3c, and S4 under active load.
# Usage: [ALGO=rr|lc] [OUT=results/failures/<tag>] ./scripts/run_failures.sh [ALL|S1|S2|S3a|S3b|S3c|S4]
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"
cd "$REPO_ROOT"

source "${SCRIPT_DIR}/common.sh"

# ALGO=rr|lc picks the selection algorithm; OUT is where raw output goes
# (must live under results/, which is mounted into the loadgen container).
ALGO="${ALGO:-rr}"
OUT="${OUT:-results}"
case "$ALGO" in
  rr) MODE="RR"; CFG_MAIN="/etc/lb/lb.yaml";    CFG_TCP="/etc/lb/lb.tcp.yaml" ;;
  lc) MODE="LC"; CFG_MAIN="/etc/lb/lb.lc.yaml"; CFG_TCP="/etc/lb/lb.lc.tcp.yaml" ;;
  *) echo "ALGO must be rr or lc" >&2; exit 2 ;;
esac
if [[ "$OUT" != results && "$OUT" != results/* ]]; then
  echo "OUT must be results or a folder under results/" >&2; exit 2
fi
mkdir -p "$OUT"
LOADGEN_PID=""

cleanup() {
  if [[ -n "${LOADGEN_PID}" ]] && kill -0 "${LOADGEN_PID}" 2>/dev/null; then
    kill "${LOADGEN_PID}" >/dev/null 2>&1 || true
    wait "${LOADGEN_PID}" >/dev/null 2>&1 || true
  fi
  restore_cluster
}
trap cleanup EXIT INT TERM

save_lb_artifacts() {
  local prefix="$1"
  docker logs lb > "${OUT}/${prefix}_lb.log" 2>&1
  curl -sS http://127.0.0.1:9090/status > "${OUT}/${prefix}_status.json"
}

run_s1() {
  echo "=== Scenario S1: docker kill + start backend-2 (probe_mode=app) ==="
  local ev="${OUT}/s1_events.log"
  : > "$ev"
  start_stack_with_config "$CFG_MAIN"

  run_loadgen_docker -mode "$MODE" -workload W1 -target 172.30.0.10:8080 -concurrency 4 -duration 14s -io-timeout 10s -out /${OUT}/s1_load.csv > ${OUT}/s1_summary.txt &
  LOADGEN_PID=$!

  sleep 3
  log_event "$ev" "action=docker_kill target=backend-2"
  docker kill backend-2 >/dev/null

  sleep 5
  log_event "$ev" "action=docker_start target=backend-2"
  docker start backend-2 >/dev/null

  wait "$LOADGEN_PID"
  LOADGEN_PID=""
  sleep 1
  save_lb_artifacts "s1"
  cat ${OUT}/s1_summary.txt
}

run_s2() {
  echo "=== Scenario S2: docker network disconnect + reconnect --ip backend-2 ==="
  local ev="${OUT}/s2_events.log"
  : > "$ev"
  start_stack_with_config "$CFG_MAIN"

  run_loadgen_docker -mode "$MODE" -workload W1 -target 172.30.0.10:8080 -concurrency 4 -duration 16s -io-timeout 8s -out /${OUT}/s2_load.csv > ${OUT}/s2_summary.txt &
  LOADGEN_PID=$!

  sleep 3
  log_event "$ev" "action=docker_network_disconnect target=backend-2"
  docker network disconnect "$NET_NAME" backend-2

  sleep 6
  log_event "$ev" "action=docker_network_connect target=backend-2 ip=172.30.0.12"
  docker network connect --ip 172.30.0.12 "$NET_NAME" backend-2

  wait "$LOADGEN_PID"
  LOADGEN_PID=""
  sleep 1
  save_lb_artifacts "s2"
  cat ${OUT}/s2_summary.txt
}

run_s3a() {
  echo "=== Scenario S3a: docker pause + unpause backend-2 (probe_mode=app) ==="
  local ev="${OUT}/s3a_events.log"
  : > "$ev"
  start_stack_with_config "$CFG_MAIN"

  run_loadgen_docker -mode "$MODE" -workload W1 -target 172.30.0.10:8080 -concurrency 4 -duration 16s -io-timeout 8s -out /${OUT}/s3a_load.csv > ${OUT}/s3a_summary.txt &
  LOADGEN_PID=$!

  sleep 3
  log_event "$ev" "action=docker_pause target=backend-2 probe_mode=app"
  docker pause backend-2 >/dev/null

  sleep 6
  log_event "$ev" "action=docker_unpause target=backend-2 probe_mode=app"
  docker unpause backend-2 >/dev/null

  wait "$LOADGEN_PID"
  LOADGEN_PID=""
  sleep 1
  save_lb_artifacts "s3a"
  cat ${OUT}/s3a_summary.txt
}

run_s3b() {
  echo "=== Scenario S3b: docker pause + unpause backend-2 (probe_mode=tcp_connect control) ==="
  local ev="${OUT}/s3b_events.log"
  : > "$ev"
  start_stack_with_config "$CFG_TCP"

  run_loadgen_docker -mode "$MODE" -workload W1 -target 172.30.0.10:8080 -concurrency 4 -duration 16s -io-timeout 4s -out /${OUT}/s3b_load.csv > ${OUT}/s3b_summary.txt &
  LOADGEN_PID=$!

  sleep 3
  log_event "$ev" "action=docker_pause target=backend-2 probe_mode=tcp_connect"
  docker pause backend-2 >/dev/null

  sleep 8
  log_event "$ev" "action=docker_unpause target=backend-2 probe_mode=tcp_connect"
  docker unpause backend-2 >/dev/null

  wait "$LOADGEN_PID"
  LOADGEN_PID=""
  sleep 1
  save_lb_artifacts "s3b"
  cat ${OUT}/s3b_summary.txt
}

run_s3c() {
  if [[ "$ALGO" != "rr" ]]; then
    echo "=== Scenario S3c skipped for ALGO=${ALGO}: it tests the existing-connection policy, which does not depend on the algorithm ==="
    return 0
  fi
  echo "=== Scenario S3c: docker pause with established connections (idle_timeout=10s + drain) ==="
  start_stack_with_config "/etc/lb/lb.idle10.yaml"

  python3 "${SCRIPT_DIR}/s3c_helper.py" ${OUT}/s3c_events.csv ${OUT}/s3c_summary.json
  # Also verify normal W1 load keeps working cleanly right after recovery.
  run_loadgen_docker -mode "$MODE" -workload W1 -target 172.30.0.10:8080 -concurrency 4 -requests 40 -out /${OUT}/s3c_post_load.csv > ${OUT}/s3c_post_summary.txt
  save_lb_artifacts "s3c"
  cat ${OUT}/s3c_summary.json
}

run_s4() {
  echo "=== Scenario S4: all backends down -> fail closed -> backend-1 restarted alone -> recovery ==="
  local ev="${OUT}/s4_events.log"
  : > "$ev"
  start_stack_with_config "$CFG_MAIN"

  run_loadgen_docker -mode "$MODE" -workload W1 -target 172.30.0.10:8080 -concurrency 4 -duration 15s -io-timeout 6s -out /${OUT}/s4_load.csv > ${OUT}/s4_summary.txt &
  LOADGEN_PID=$!

  sleep 3
  log_event "$ev" "action=docker_kill target=all_backends"
  docker kill backend-1 backend-2 backend-3 backend-4 >/dev/null

  sleep 5
  # Approved scope: restart ONE backend and check service resumes once it is UP.
  log_event "$ev" "action=docker_start target=backend-1"
  docker start backend-1 >/dev/null

  sleep 3
  log_event "$ev" "action=docker_start target=backend-2,backend-3,backend-4"
  docker start backend-2 backend-3 backend-4 >/dev/null

  wait "$LOADGEN_PID"
  LOADGEN_PID=""
  sleep 2
  save_lb_artifacts "s4"
  cat ${OUT}/s4_summary.txt
}

target="${1:-ALL}"
case "$target" in
  ALL)
    run_s1
    run_s2
    run_s3a
    run_s3b
    run_s3c
    run_s4
    ;;
  S1) run_s1 ;;
  S2) run_s2 ;;
  S3a) run_s3a ;;
  S3b) run_s3b ;;
  S3c) run_s3c ;;
  S4) run_s4 ;;
  *)
    echo "usage: $0 [ALL|S1|S2|S3a|S3b|S3c|S4]" >&2
    exit 2
    ;;
esac
