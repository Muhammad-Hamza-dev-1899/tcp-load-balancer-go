#!/usr/bin/env bash
# Run failure scenarios S1, S2, S3a, S3b, S3c, and S4 under active load.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"
cd "$REPO_ROOT"

source "${SCRIPT_DIR}/common.sh"

mkdir -p results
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
  docker logs lb > "results/${prefix}_lb.log" 2>&1
  curl -sS http://127.0.0.1:9090/status > "results/${prefix}_status.json"
}

run_s1() {
  echo "=== Scenario S1: docker kill + start backend-2 (probe_mode=app) ==="
  local ev="results/s1_events.log"
  : > "$ev"
  start_stack_with_config "/etc/lb/lb.yaml"

  run_loadgen_docker -mode RR -workload W1 -target 172.30.0.10:8080 -concurrency 4 -duration 14s -io-timeout 10s -out /results/s1_load.csv > results/s1_summary.txt &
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
  cat results/s1_summary.txt
}

run_s2() {
  echo "=== Scenario S2: docker network disconnect + reconnect --ip backend-2 ==="
  local ev="results/s2_events.log"
  : > "$ev"
  start_stack_with_config "/etc/lb/lb.yaml"

  run_loadgen_docker -mode RR -workload W1 -target 172.30.0.10:8080 -concurrency 4 -duration 16s -io-timeout 8s -out /results/s2_load.csv > results/s2_summary.txt &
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
  cat results/s2_summary.txt
}

run_s3a() {
  echo "=== Scenario S3a: docker pause + unpause backend-2 (probe_mode=app) ==="
  local ev="results/s3a_events.log"
  : > "$ev"
  start_stack_with_config "/etc/lb/lb.yaml"

  run_loadgen_docker -mode RR -workload W1 -target 172.30.0.10:8080 -concurrency 4 -duration 16s -io-timeout 8s -out /results/s3a_load.csv > results/s3a_summary.txt &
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
  cat results/s3a_summary.txt
}

run_s3b() {
  echo "=== Scenario S3b: docker pause + unpause backend-2 (probe_mode=tcp_connect control) ==="
  local ev="results/s3b_events.log"
  : > "$ev"
  start_stack_with_config "/etc/lb/lb.tcp.yaml"

  run_loadgen_docker -mode RR -workload W1 -target 172.30.0.10:8080 -concurrency 4 -duration 16s -io-timeout 4s -out /results/s3b_load.csv > results/s3b_summary.txt &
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
  cat results/s3b_summary.txt
}

run_s3c() {
  echo "=== Scenario S3c: docker pause with established connections (idle_timeout=10s + drain) ==="
  start_stack_with_config "/etc/lb/lb.idle10.yaml"

  python3 "${SCRIPT_DIR}/s3c_helper.py" results/s3c_events.csv results/s3c_summary.json
  # Also verify normal W1 load keeps working cleanly right after recovery.
  run_loadgen_docker -mode RR -workload W1 -target 172.30.0.10:8080 -concurrency 4 -requests 40 -out /results/s3c_post_load.csv > results/s3c_post_summary.txt
  save_lb_artifacts "s3c"
  cat results/s3c_summary.json
}

run_s4() {
  echo "=== Scenario S4: all backends down -> fail closed -> recovery ==="
  local ev="results/s4_events.log"
  : > "$ev"
  start_stack_with_config "/etc/lb/lb.yaml"

  run_loadgen_docker -mode RR -workload W1 -target 172.30.0.10:8080 -concurrency 4 -duration 15s -io-timeout 6s -out /results/s4_load.csv > results/s4_summary.txt &
  LOADGEN_PID=$!

  sleep 3
  log_event "$ev" "action=docker_kill target=all_backends"
  docker kill backend-1 backend-2 backend-3 backend-4 >/dev/null

  sleep 5
  log_event "$ev" "action=docker_start target=all_backends"
  docker start backend-1 backend-2 backend-3 backend-4 >/dev/null

  wait "$LOADGEN_PID"
  LOADGEN_PID=""
  sleep 2
  save_lb_artifacts "s4"
  cat results/s4_summary.txt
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
