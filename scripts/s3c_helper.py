#!/usr/bin/env python3
"""Drive S3c: established connections during docker pause -> idle_timeout (10s) and natural drain on unpause."""

import json
import socket
import subprocess
import sys
import time
import urllib.request
from datetime import datetime, timezone


def utc_ms() -> str:
    return datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%S.%f")[:-3] + "Z"


def get_status() -> dict:
    with urllib.request.urlopen("http://127.0.0.1:9090/status", timeout=2.0) as r:
        return json.loads(r.read().decode())


def backend_status(addr: str) -> dict:
    for b in get_status()["backends"]:
        if b["address"] == addr:
            return b
    raise KeyError(addr)


def open_echo_on(target_addr: str, want_id: str, host="127.0.0.1", port=8080) -> socket.socket:
    """Open ECHO connections via LB round-robin until one lands on want_id; close others."""
    held = []
    for _ in range(16):
        s = socket.create_connection((host, port), timeout=5.0)
        s.sendall(b"ECHO\nhi\n")
        buf = b""
        while b"\nhi\n" not in buf:
            chunk = s.recv(1024)
            if not chunk:
                break
            buf += chunk
        bid = buf.split(b"\n", 1)[0].decode().strip()
        if bid == want_id:
            for other in held:
                other.close()
            return s
        s.close()
    raise RuntimeError(f"could not land connection on {want_id}")


def wait_backend_state(addr: str, want_state: str, timeout: float = 5.0) -> dict:
    deadline = time.time() + timeout
    while time.time() < deadline:
        st = backend_status(addr)
        if st["state"] == want_state:
            return st
        time.sleep(0.1)
    raise TimeoutError(f"{addr} did not reach {want_state} within {timeout}s")


def main() -> None:
    events_path = sys.argv[1]
    summary_path = sys.argv[2]
    b2_addr = "172.30.0.12:8092"
    b1_addr = "172.30.0.11:8091"

    events = []

    def log(action: str, detail: str = "") -> str:
        ts = utc_ms()
        events.append((ts, action, detail))
        print(f"ts={ts} action={action} {detail}", flush=True)
        return ts

    # Phase 1: Two established connections on backend-2 (+ 1 control on backend-1) hit 10s idle_timeout while paused.
    c_b2_a = open_echo_on(b2_addr, "backend-2")
    c_b2_b = open_echo_on(b2_addr, "backend-2")
    c_b1 = open_echo_on(b1_addr, "backend-1")

    st_before = backend_status(b2_addr)
    log("pre_pause_status", f"state={st_before['state']} active={st_before['active']}")
    assert st_before["active"] == 2, f"expected active=2 on backend-2, got {st_before['active']}"

    pause1_ts = log("docker_pause", "target=backend-2 phase=idle_timeout")
    pause1_t0 = time.monotonic()
    subprocess.run(["docker", "pause", "backend-2"], check=True)

    st_down = wait_backend_state(b2_addr, "DOWN", timeout=5.0)
    down_ts = log("lb_marked_down", f"state={st_down['state']} active={st_down['active']}")
    assert st_down["active"] == 2, f"F8 violated: active dropped to {st_down['active']} when marked DOWN"

    # Wait for LB idle_timeout (10s) to close both paused backend-2 sockets.
    c_b2_a.settimeout(15.0)
    c_b2_b.settimeout(15.0)
    data_a = c_b2_a.recv(1024)
    closed_a_s = time.monotonic() - pause1_t0
    close_a_ts = log("paused_conn_closed_1", f"elapsed_s={closed_a_s:.3f} bytes={len(data_a)}")

    data_b = c_b2_b.recv(1024)
    closed_b_s = time.monotonic() - pause1_t0
    close_b_ts = log("paused_conn_closed_2", f"elapsed_s={closed_b_s:.3f} bytes={len(data_b)}")

    c_b2_a.close()
    c_b2_b.close()
    time.sleep(0.2)

    st_after_idle = backend_status(b2_addr)
    log("post_idle_timeout_status", f"state={st_after_idle['state']} active={st_after_idle['active']}")
    assert st_after_idle["active"] == 0, f"expected active=0 after idle_timeout, got {st_after_idle['active']}"

    # Control connection on backend-1 should have timed out around ~10s too because it was idle.
    c_b1.settimeout(2.0)
    ctrl_closed = False
    try:
        if c_b1.recv(1024) == b"":
            ctrl_closed = True
    except socket.timeout:
        ctrl_closed = False
    c_b1.close()

    unpause1_ts = log("docker_unpause", "target=backend-2 phase=idle_timeout")
    subprocess.run(["docker", "unpause", "backend-2"], check=True)
    wait_backend_state(b2_addr, "UP", timeout=5.0)
    log("lb_recovered_up", f"target={b2_addr}")

    # Phase 2: Established connection on backend-2 drains naturally if unpaused BEFORE 10s idle_timeout.
    c_drain = open_echo_on(b2_addr, "backend-2")
    st_drain_pre = backend_status(b2_addr)
    log("pre_pause_drain", f"state={st_drain_pre['state']} active={st_drain_pre['active']}")

    log("docker_pause", "target=backend-2 phase=drain")
    subprocess.run(["docker", "pause", "backend-2"], check=True)
    st_drain_down = wait_backend_state(b2_addr, "DOWN", timeout=5.0)
    log("lb_marked_down_during_drain", f"state={st_drain_down['state']} active={st_drain_down['active']}")
    assert st_drain_down["active"] == 1, f"F8 violated: active={st_drain_down['active']}"

    log("docker_unpause", "target=backend-2 phase=drain")
    subprocess.run(["docker", "unpause", "backend-2"], check=True)

    # Send data on the existing connection BEFORE backend-2 returns UP: must drain cleanly!
    c_drain.settimeout(5.0)
    c_drain.sendall(b"drain-ok\n")
    c_drain.shutdown(socket.SHUT_WR)
    echoed = b""
    while True:
        chunk = c_drain.recv(1024)
        if not chunk:
            break
        echoed += chunk
    c_drain.close()
    drain_ok = echoed == b"drain-ok\n"
    log("drain_completed", f"ok={drain_ok} echoed={echoed!r}")
    assert drain_ok, f"drain failed: got {echoed!r}"

    wait_backend_state(b2_addr, "UP", timeout=5.0)
    time.sleep(0.1)
    st_final = backend_status(b2_addr)
    log("final_status", f"state={st_final['state']} active={st_final['active']}")

    with open(events_path, "w", encoding="utf-8") as f:
        f.write("timestamp_utc,action,detail\n")
        for ts, action, detail in events:
            f.write(f"{ts},{action},\"{detail}\"\n")

    with open(summary_path, "w", encoding="utf-8") as f:
        json.dump(
            {
                "pause_ts": pause1_ts,
                "down_ts": down_ts,
                "unpause_ts": unpause1_ts,
                "active_while_down": st_down["active"],
                "idle_close_1_s": round(closed_a_s, 3),
                "idle_close_2_s": round(closed_b_s, 3),
                "idle_close_1_ts": close_a_ts,
                "idle_close_2_ts": close_b_ts,
                "active_after_idle": st_after_idle["active"],
                "ctrl_closed_after_idle": ctrl_closed,
                "drain_after_unpause_ok": drain_ok,
                "final_active": st_final["active"],
            },
            f,
            indent=2,
        )


if __name__ == "__main__":
    main()
