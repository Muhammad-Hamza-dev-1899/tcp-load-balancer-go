#!/usr/bin/env bash
# Packet capture on the Compose bridge (planned Figure E). Records, in order:
#   1. health probes (PING/PONG) while idle
#   2. one W1 request: client->LB handshake, then a separate LB->backend connection
#   3. one 2 KiB ECHO with client half-close (FIN relayed with CloseWrite)
#   4. backend-2 killed: probes fail, backend marked DOWN
#   5. all backends killed: one request is failed closed by the LB
#   6. backends restarted
# Needs dumpcap with cap_net_raw (Linux: user in the "wireshark" group); no sudo.
# Output: docs/results/capture/lb_demo.pcapng (open in Wireshark) and a text dump.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"
cd "$REPO_ROOT"

source "${SCRIPT_DIR}/common.sh"

RAW="results/capture"
DOC="docs/results/capture"
mkdir -p "$RAW" "$DOC"
PCAP="${DOC}/lb_demo.pcapng"
EV="${DOC}/capture_events.log"
DUMP_PID=""

cleanup() {
  [[ -n "$DUMP_PID" ]] && kill "$DUMP_PID" 2>/dev/null || true
  restore_cluster
}
trap cleanup EXIT INT TERM

start_stack_with_config "/etc/lb/lb.yaml"
BR="br-$(docker network inspect -f '{{.Id}}' "$NET_NAME" | cut -c1-12)"
: > "$EV"
rm -f "$PCAP"

# Exclude :9090 so status polling by these scripts does not clutter the trace.
dumpcap -q -i "$BR" -f "(arp or (tcp and net 172.30.0.0/24)) and not port 9090" -w "$PCAP" &
DUMP_PID=$!
sleep 2

log_event "$EV" "step=1 idle_health_probes"
sleep 1.2

log_event "$EV" "step=2 w1_request via LB (REQ 50 1024)"
run_loadgen_docker -mode RR -workload W1 -target 172.30.0.10:8080 -concurrency 1 -requests 1 -bytes 1024 -out "/${RAW}/w1.csv"
sleep 0.5

log_event "$EV" "step=3 echo_half_close via LB (ECHO 2048 bytes, client FIN)"
run_loadgen_docker -mode RR -workload W3 -target 172.30.0.10:8080 -concurrency 1 -requests 1 -bytes 2048 -out "/${RAW}/echo.csv"
sleep 0.5

log_event "$EV" "step=4 docker_kill backend-2"
docker kill backend-2 >/dev/null
sleep 2.5

log_event "$EV" "step=5 docker_kill backend-1 backend-3 backend-4"
docker kill backend-1 backend-3 backend-4 >/dev/null
sleep 2.5
log_event "$EV" "step=5 request_while_all_down (expect fail closed)"
run_loadgen_docker -mode RR -workload W1 -target 172.30.0.10:8080 -concurrency 1 -requests 1 -out "/${RAW}/failclosed.csv" || true
sleep 0.5

log_event "$EV" "step=6 docker_start all backends"
restore_cluster
wait_lb_up
sleep 0.5

kill "$DUMP_PID"
wait "$DUMP_PID" 2>/dev/null || true
DUMP_PID=""

docker logs lb > "${DOC}/capture_lb.log" 2>&1
tcpdump -r "$PCAP" -nn -tttt 2>/dev/null > "${DOC}/lb_demo.txt"
echo "packets: $(wc -l < "${DOC}/lb_demo.txt")  pcap: ${PCAP}"
