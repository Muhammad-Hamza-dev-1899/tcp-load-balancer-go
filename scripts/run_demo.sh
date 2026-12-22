#!/usr/bin/env bash
# Live demonstration (about 70 seconds): start-up, normal traffic, integrity, crash,
# recovery, frozen backend, total outage, and round-robin vs least-connections with a
# slow backend. Leaves the default stack running (round-robin, 4 backends).
#
#   ./scripts/run_demo.sh            # runs straight through
#   STEP=1 ./scripts/run_demo.sh     # waits for Enter before each part (presenting)
#
# In two other terminals:
#   bin/status -interval 500ms
#   docker logs -f lb 2>&1 | grep health
set -euo pipefail
cd "$(dirname "$0")/.."
# shellcheck source=scripts/common.sh
source scripts/common.sh

STEP="${STEP:-0}"
DC=(docker compose --progress quiet -f "$COMPOSE_FILE")

part() {
  if [[ "$STEP" == 1 ]]; then read -r -p "[Enter] next: $1 " _; fi
  printf '\n=== %s\n' "$1"
}
note() { printf '# %s\n' "$*"; }
run() { printf '$ %s\n' "$*"; "$@"; }

cleanup() {
  unset B4_EXTRA_DELAY LB_CONFIG
  restore_cluster
  "${DC[@]}" up -d -t 1 >/dev/null 2>&1 || true
}
trap cleanup EXIT

go build -o bin/ ./cmd/...

part "1. Start the system"
note "4 backends and the load balancer, each in its own container"
run "${DC[@]}" up -d -t 1
wait_lb_up
docker compose -f "$COMPOSE_FILE" ps --format 'table {{.Name}}\t{{.State}}\t{{.Service}}'
sleep 3

part "2. Normal traffic, round-robin"
note "400 requests, 20 clients: expect 100 per backend"
run bin/loadgen -workload W1 -requests 400 -concurrency 20
sleep 4

part "3. Data integrity"
note "10 MiB echoed through the proxy, SHA-256 checked by the client"
run bin/loadgen -workload W3 -requests 8 -concurrency 2
sleep 4

part "4. Crash: kill backend-2 under load"
note "traffic keeps flowing; watch backend-2 go DOWN after 3 failed probes"
bin/loadgen -workload W1 -duration 9s -concurrency 4 >/tmp/demo_lg.$$ 2>&1 &
lg=$!
printf '$ bin/loadgen -workload W1 -duration 9s -concurrency 4 &\n'
sleep 3
run docker kill backend-2
wait "$lg" || true
cat /tmp/demo_lg.$$; rm -f /tmp/demo_lg.$$
sleep 4

part "5. Recovery"
note "UP again after 2 successful probes, then it receives traffic"
run docker start backend-2
sleep 2.5
run bin/loadgen -workload W1 -requests 80 -concurrency 8
sleep 3

part "6. Frozen backend"
note "paused process: the kernel still accepts TCP, but PING gets no PONG"
run docker pause backend-3
sleep 3.5
run docker unpause backend-3
sleep 3

part "7. All backends down: fail closed"
run docker kill backend-1 backend-2 backend-3 backend-4
sleep 2.5
note "no healthy backend: the LB drops the client at once instead of hanging"
run bin/loadgen -workload W1 -requests 5 -concurrency 1 || true
sleep 2
run docker start backend-1
sleep 2
note "service resumes on the first backend that returns"
run bin/loadgen -workload W1 -requests 20 -concurrency 4
sleep 3

part "8. Slow backend: round-robin vs least-connections"
note "backend-4 answers 200 ms slower"
restore_cluster
export B4_EXTRA_DELAY=200ms
printf '$ B4_EXTRA_DELAY=200ms %s\n' "${DC[*]} up -d -t 1"
"${DC[@]}" up -d -t 1
wait_lb_up
run bin/loadgen -workload W1 -requests 400 -concurrency 20 -mode RR
sleep 3
note "same load, least-connections"
export LB_CONFIG=/etc/lb/lb.lc.yaml
printf '$ B4_EXTRA_DELAY=200ms LB_CONFIG=%s %s\n' "$LB_CONFIG" "${DC[*]} up -d -t 1"
"${DC[@]}" up -d -t 1
wait_lb_up
run bin/loadgen -workload W1 -requests 400 -concurrency 20 -mode LC
sleep 5

printf '\n=== Demo complete\n'
