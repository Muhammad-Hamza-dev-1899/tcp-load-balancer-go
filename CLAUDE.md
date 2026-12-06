# Project Context: Layer 4 TCP Load Balancer with Health Checks & Failover

Act as my senior systems-programming pair programmer. Help me build, test, and verify a Layer 4 TCP load balancer in Go for my Computer Networks semester project.

## Working Rules (Important)
1. **Work in small vertical milestones**—do NOT dump the entire codebase at once. Wait for me to verify each milestone before moving to the next.
2. **Teach as we build:** I have an individual technical viva and live debugging assessment, so briefly explain key networking and concurrency decisions (e.g., `CloseWrite()`, goroutine cleanup, mutex vs. atomics, fixed-period tickers) whenever we write them.
3. **Keep code clean, idiomatic, and minimal.** Do not over-engineer or add frameworks/features outside the spec.
4. **Always include verification steps** (commands to run, `go test -race`, and acceptance checks) at the end of each milestone.

## Environment & Constraints
- **OS & Tools:** Native Ubuntu 26.04, Go 1.26, Docker Engine + Docker Compose (working without `sudo`).
- **Repo layout:** `~/Desktop/CN_Project_Load_Balancer` (`go mod init github.com/Muhammad-Hamza-dev-1899/3rd_Semester_CN_Project_TCP_Load_Balancer_and_Health_Checker`) with `cmd/lb`, `cmd/backend`, `cmd/loadgen`, `cmd/status` (or CLI viewer), `internal/`, `deploy/`, `configs/`, `scripts/`.
- **Allowed dependencies:** Go standard library (`net`, `sync`, `sync/atomic`, `time`, `context`, `encoding/json`, `net/http` for `/status` only) + `gopkg.in/yaml.v3` ONLY. Python (`pandas`, `matplotlib`) for experiment plotting scripts.
- **Strictly Layer 4 (IPv4 TCP).** Out of scope (do NOT add): HTTP/L7 routing, TLS termination, caching, sticky sessions, UDP, HAProxy, or optional extensions (weighted balancing / backpressure queues) until all compulsory features and experiments are complete.

## System Architecture & Ports
- **Load Balancer:** listens on TCP `:8080` for clients; serves JSON status over HTTP on `:9090/status`.
- **Backends:** 4 controlled Go backend servers (`backend-1` to `backend-4`) on ports `:8091`–`:8094` on a shared Docker Compose user-defined bridge network.
- **Load Generator:** student-written Go tool (`cmd/loadgen`) supporting direct-to-backend baseline (`D0`), single-backend proxy (`P1`), and 4-backend `RR` / `LC`.

## Compulsory Features (F1–F11) & Exact Behavior
- **F1 Bidirectional TCP Relay:** Accept client on `:8080`, dial selected backend, copy bytes concurrently in both directions (2 goroutines per connection). Propagate TCP half-close cleanly using `CloseWrite()` on `*net.TCPConn`. 10 MB echo must match SHA-256 100%.
- **F2 Concurrency:** Handle at least 100 simultaneous client connections cleanly with zero data races (`go test -race`).
- **F3 Round-Robin (`round_robin`):** Cycle over healthy backends only (400 sequential connections across 4 healthy backends -> 100 ± 1 each).
- **F4 Least-Connections (`least_conn`) & Accounting:** Pick healthy backend with lowest active count (tie-break via rotating index). Increment on selection, decrement **exactly once** via `defer` on any exit path. Counts must return to 0 when idle.
- **F5 Active Health Checks:**
  - Fixed-period probing per backend (`inter=500ms`, `timeout=300ms`, `fall=3`, `rise=2`) using a ticker so timed-out probes don't drift the period (worst-case detection ≤ ~1.8s).
  - Probe must perform TCP connect + send a small application-level health request + verify expected reply within `timeout` (catches frozen apps where kernel still accepts handshakes).
  - Also support a config option (e.g., `probe_mode: "app"` vs `"tcp_connect"`) so we can run the bare-connect control test for `docker pause`.
  - Initial backend state is `DOWN` until `rise` consecutive probes succeed. Log every UP/DOWN state change with UTC millisecond timestamps.
- **F6 Failover & Retries:** Never select a `DOWN` backend. On dial failure (refused or connect timeout), release counter and retry another healthy backend up to `max_retries` (default 2) **only before any client bytes are forwarded**. Never replay data after forwarding starts. If all backends are `DOWN`, **fail closed** (close client socket immediately and log).
- **F7 Timeouts & Cleanup:** Configurable `connect_timeout` (default `1s`), `idle_timeout` (default `60s`, settable to `10s` for failure tests), and `probe_timeout` (`300ms`). Close both sockets on any error/timeout; no goroutine or FD leaks (established sockets and `/proc/<pid>/fd` return to idle baseline; `TIME_WAIT` from probes is expected).
- **F8 Existing-Connection Policy:** Established connections to a failed backend end on socket error or idle timeout (no migration, no replay). Marking a backend `DOWN` via health checks does NOT forcibly kill its active connections—they drain naturally.
- **F9 Status View:** HTTP `GET :9090/status` returns JSON per backend: address, health state, last state change timestamp, active connections, total connections served, bytes in/out. Include a small terminal/CLI table viewer.
- **F10 YAML Configuration:** Load and validate `listen_addr`, `status_addr`, `algorithm`, `backends`, `inter`, `timeout`, `fall`, `rise`, `probe_mode`, `connect_timeout`, `idle_timeout`, `max_retries`. Reject invalid config at startup with a clear error.
- **F11 Test Tooling & Experiments:**
  - Controlled backend (`cmd/backend`): supports our health probe, echo/request-response with configurable delay & payload size, reports its own backend ID, and logs per-connection events.
  - Load generator (`cmd/loadgen`): supports W1 (uniform: 4 KB, 50 ms delay), W2 (variable: 80% 50 ms, 20% 2–5 s), W3 (bulk 10 MB echo with SHA-256 check); outputs per-connection CSV (start time, connect time, TTFB, completion latency, backend ID, bytes sent/recv, outcome/error).
  - Scripts for failure injection (`docker kill`, `docker network disconnect`, `docker pause`) logging exact command timestamps for scenarios S1, S2, S3a, S3b, S3c, and S4, plus Python scripts for summary tables and plots.

## What to Do Right Now (Start Here)
Before writing all modules, help me lock in our **wire protocol** (how `cmd/backend` distinguishes a health probe from a W1/W2/W3 client request cleanly without breaking raw Layer 4 echoing) and our **YAML config schema**, then build **Milestone 1**:
1. Minimal `cmd/backend` (echo + health probe handler).
2. Minimal `cmd/lb` (bidirectional TCP relay with `CloseWrite()`).
3. A quick Go test or tool verifying a **10 MB random payload echoed through the relay matches SHA-256 100%**.
4. Minimal multi-stage `Dockerfile` and `deploy/docker-compose.yml` for the 4 backends on a user-defined bridge network.

Propose the wire protocol and YAML schema first, wait for my okay, and then let's implement Milestone 1 step-by-step.
