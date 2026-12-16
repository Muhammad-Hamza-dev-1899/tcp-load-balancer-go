#!/usr/bin/env bash
# Shared helpers for experiment scripts. Only touches containers/networks
# defined in deploy/docker-compose.yml.

COMPOSE_FILE="${COMPOSE_FILE:-deploy/docker-compose.yml}"
NET_NAME="${NET_NAME:-tcp-loadbalancer_lbnet}"

utc_ms() {
  date -u +"%Y-%m-%dT%H:%M:%S.%3NZ"
}

log_event() {
  local logfile="$1"
  local msg="$2"
  local ts
  ts="$(utc_ms)"
  printf 'ts=%s %s\n' "$ts" "$msg" | tee -a "$logfile"
}

# Restore only our project's 4 backend containers and their static IPs.
restore_cluster() {
  local i ip cname connected
  for i in 1 2 3 4; do
    cname="backend-${i}"
    ip="172.30.0.1${i}"
    docker unpause "$cname" >/dev/null 2>&1 || true
    docker start "$cname" >/dev/null 2>&1 || true
    connected="$(docker inspect -f "{{if index .NetworkSettings.Networks \"${NET_NAME}\"}}yes{{end}}" "$cname" 2>/dev/null || true)"
    if [[ "$connected" != "yes" ]]; then
      docker network connect --ip "$ip" "$NET_NAME" "$cname" >/dev/null 2>&1 || true
    fi
  done
}

# Start backends + lb cleanly with the specified config path inside the lb container.
start_stack_with_config() {
  local lb_cfg="$1"
  restore_cluster
  LB_CONFIG="$lb_cfg" docker compose -f "$COMPOSE_FILE" up -d --force-recreate lb >/dev/null
  wait_lb_up
}

# Wait until GET http://127.0.0.1:9090/status reports every configured backend UP.
wait_lb_up() {
  python3 - <<'PY'
import json, sys, time, urllib.request

deadline = time.time() + 15.0
while time.time() < deadline:
    try:
        with urllib.request.urlopen("http://127.0.0.1:9090/status", timeout=1.0) as resp:
            data = json.loads(resp.read().decode())
        bs = data.get("backends", [])
        if bs and all(b.get("state") == "UP" for b in bs):
            sys.exit(0)
    except Exception:
        pass
    time.sleep(0.2)
print("timed out waiting for all backends UP", file=sys.stderr)
sys.exit(1)
PY
}

run_loadgen_docker() {
  docker compose -f "$COMPOSE_FILE" run --rm -T -u "$(id -u):$(id -g)" loadgen "$@"
}
