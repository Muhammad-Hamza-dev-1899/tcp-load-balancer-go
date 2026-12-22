# Technical Specification: Layer 4 TCP Load Balancer with Health Checks and Failover

## Overview and Scope

- **Protocol scope:** Strictly Layer 4 (IPv4 TCP). Out of scope: HTTP/L7 routing, TLS termination, caching, sticky sessions, UDP, weighted balancing, and backpressure queues.
- **Dependencies:** Go standard library (`net`, `sync`, `sync/atomic`, `time`, `context`, `encoding/json`, `net/http` for `/status` only) plus `gopkg.in/yaml.v3`. Python (`pandas`, `matplotlib`) for experiment analysis and plotting scripts.
- **System Architecture & Ports:**
  - **Load Balancer (`cmd/lb`):** listens on TCP `:8080` for clients; serves JSON status over HTTP on `:9090/status`.
  - **Backends (`cmd/backend`):** 4 controlled Go servers (`backend-1` to `backend-4`) on ports `:8091`–`:8094` inside a shared Docker Compose user-defined bridge network (`172.30.0.0/24`).
  - **Load Generator (`cmd/loadgen`):** Go benchmark tool supporting direct-to-backend (`D0`), single-backend proxy (`P1`), and 4-backend `RR` / `LC`.

## Compulsory Features (F1–F11)

- **F1 Bidirectional TCP Relay:** Accept client on `:8080`, dial selected backend, copy bytes concurrently in both directions (2 goroutines per connection). Propagate TCP half-close cleanly using `CloseWrite()` on `*net.TCPConn`. A 10 MiB echo must match SHA-256 100%.
- **F2 Concurrency:** Handle at least 100 simultaneous client connections cleanly with zero data races (`go test -race`). Verified by `scripts/run_concurrency.sh`: 100 connections held open at once (`active=100`, LB FDs 8 → 208 → 8), plus a W1 sweep at 25 / 50 / 100 clients.
- **F3 Round-Robin (`round_robin`):** Cycle over healthy backends only (400 sequential connections across 4 healthy backends -> `100 ± 1` each).
- **F4 Least-Connections (`least_conn`) & Accounting:** Pick healthy backend with lowest active count (tie-break via rotating index). Increment on selection, decrement **exactly once** on any exit path. Counts must return to `0` when idle.
- **F5 Active Health Checks:**
  - Fixed-period probing per backend (`inter=500ms`, `timeout=300ms`, `fall=3`, `rise=2`) using a ticker so timed-out probes do not drift the period (worst-case detection `<= ~1.8s`).
  - `probe_mode: "app"` connects, sends `PING\n`, and verifies a `PONG ` reply within `timeout` (catching frozen processes where the kernel still completes TCP handshakes).
  - `probe_mode: "tcp_connect"` tests TCP handshake connectivity only (control comparison for `docker pause`).
  - Initial backend state is `DOWN` until `rise` consecutive probes succeed. Every UP/DOWN state change is logged with a UTC millisecond timestamp.
- **F6 Failover & Retries:** Never select a `DOWN` backend. On dial failure (refused or connect timeout), release counter and retry another untried healthy backend up to `max_retries` (default `2`) **only before any client bytes are forwarded**. Never replay data after forwarding starts. If all backends are `DOWN`, **fail closed** (close client socket immediately and log).
- **F7 Timeouts & Cleanup:** Configurable `connect_timeout` (default `1s`), `idle_timeout` (default `60s`, configurable to `10s` via `configs/lb.idle10.yaml`), and `health.timeout` (`300ms`). Close both sockets on any error/timeout; zero goroutine or FD leaks (`/proc/<pid>/fd` returns to idle baseline; kernel `TIME_WAIT` entries from short-lived probes are expected).
- **F8 Existing-Connection Policy:** Established connections to a failed backend end on socket error or idle timeout (no migration, no replay). Marking a backend `DOWN` via health checks does not forcibly close its active connections; they drain naturally.
- **F9 Status View:** HTTP `GET :9090/status` returns JSON per backend: address, health state, last state change timestamp, active connections, total connections served, bytes in/out, alongside `cmd/status` for aligned terminal display.
- **F10 YAML Configuration:** Load and validate `listen_addr`, `status_addr`, `algorithm`, `backends`, `health.*` (`inter`, `timeout`, `fall`, `rise`, `probe_mode`), `connect_timeout`, `idle_timeout`, `max_retries`. Reject unknown keys and invalid settings at startup.
- **F11 Test Tooling & Experiments:**
  - Controlled backend (`cmd/backend`) supporting `PING`, `REQ <delay_ms> <bytes>`, and `ECHO`.
  - Load generator (`cmd/loadgen`) supporting W1 (`4 KB`, `50 ms`), W2 (`80% 50 ms`, `20% 2–5 s`), W3 (`10 MiB` echo with SHA-256 verification), and per-connection CSV logs.
  - Scripts for failure injection (`S1`, `S2`, `S3a`, `S3b`, `S3c`, `S4`), performance matrix (`D0`, `P1`, `RR`, `LC`), concurrency sweep and 100-connection hold test, FD leak verification, and plotting. Scenario names differ from Submission 1; see the mapping in `README.md` and `docs/scope-comparison.md`.
