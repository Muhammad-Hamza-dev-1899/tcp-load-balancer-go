#!/usr/bin/env bash
# Compare LB open FD count (/proc/1/fd) and active connections before load,
# during load, and after going idle (including idle_timeout disconnects).
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"
cd "$REPO_ROOT"

source "${SCRIPT_DIR}/common.sh"

mkdir -p results
trap restore_cluster EXIT INT TERM

sample_lb() {
  local phase="$1"
  local ts fds active up
  ts="$(utc_ms)"
  fds="$(docker exec lb sh -c 'ls -1 /proc/1/fd | wc -l' | tr -d '[:space:]')"
  read -r active up <<<"$(python3 - <<'PY'
import json, urllib.request
with urllib.request.urlopen("http://127.0.0.1:9090/status", timeout=2.0) as r:
    d = json.loads(r.read().decode())
bs = d["backends"]
print(sum(b["active"] for b in bs), sum(1 for b in bs if b["healthy"]))
PY
)"
  printf '%s,%s,%s,%s,%s\n' "$ts" "$phase" "$fds" "$active" "$up" | tee -a results/leak_check.csv
}

start_stack_with_config "/etc/lb/lb.idle10.yaml"

printf 'timestamp_utc,phase,open_fds,active_connections,healthy_backends\n' > results/leak_check.csv
sleep 1
sample_lb "before_load"

# Launch concurrent W1 + W3 load plus silent connections that hit idle_timeout=10s.
run_loadgen_docker -mode RR -workload W1 -target 172.30.0.10:8080 -concurrency 20 -requests 200 -out /results/leak_w1.csv >/dev/null &
p_w1=$!
python3 - <<'PY' &
import socket, time
socks = [socket.create_connection(("127.0.0.1", 8080), timeout=3.0) for _ in range(8)]
time.sleep(1.5)
for s in socks:
    s.settimeout(12.0)
    try:
        while s.recv(1024):
            pass
    except Exception:
        pass
    s.close()
PY
p_idle=$!

sleep 0.5
sample_lb "during_load"

wait "$p_w1"
run_loadgen_docker -mode RR -workload W3 -target 172.30.0.10:8080 -concurrency 4 -requests 8 -out /results/leak_w3.csv >/dev/null
wait "$p_idle"

# Allow in-flight probe FDs (if any) to close cleanly and check idle baseline.
sleep 2
sample_lb "after_idle"
