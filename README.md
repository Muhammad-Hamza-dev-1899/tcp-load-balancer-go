# Layer 4 TCP Load Balancer and Health Checker

A Layer 4 (IPv4 TCP) reverse proxy and load balancer written in Go. It relays raw TCP byte streams between clients and upstream backends, maintains half-close semantics with `CloseWrite()`, balances connections using Round-Robin or Least-Connections, probes backends on fixed periods, retries failed dials before forwarding begins, enforces bidirectional idle timeouts, and exposes live JSON metrics over HTTP.

## Architecture

```
                         +-----------------------------+
  TCP clients ---------> | :8080   proxy.Serve         | ----> 172.30.0.11:8091 (backend-1)
  (W1 / W2 / W3)         |   pool (round_robin /       | ----> 172.30.0.12:8092 (backend-2)
                         |         least_conn)         | ----> 172.30.0.13:8093 (backend-3)
                         |   bidirectional Relay       | ----> 172.30.0.14:8094 (backend-4)
                         |                             |
  cmd/status ----------> | :9090   GET /status (JSON)  |
                         |   health.Checker (ticker) --+----> PING\n / tcp_connect probes
                         +-----------------------------+
                                  Docker bridge: 172.30.0.0/24 (lb at 172.30.0.10)
```

- **Relay (`internal/proxy`)**: Two goroutines per connection copy `client -> backend` and `backend -> client` concurrently, calling `CloseWrite()` on clean EOF and closing both sockets on error or shared idle timeout.
- **Pool (`internal/pool`)**: Protects selection (`round_robin` or `least_conn`) plus active connection increment under a mutex, and tracks health state, last transition timestamp, active/total counts, and live byte counters atomically.
- **Health Checker (`internal/health`)**: Runs one goroutine per backend on a fixed `time.Ticker` (`inter`), enforces one `timeout` across dial and reply, and updates `UP`/`DOWN` state after `rise`/`fall` consecutive results without closing established connections.
- **Status (`internal/status`, `cmd/status`)**: Serves per-backend JSON at `GET /status` on `status_addr` and formats it into an aligned terminal table.

## Wire Protocol

The controlled test backend (`internal/backend/server.go`) multiplexes probe and benchmark traffic using the first `\n`-terminated command line:

| Client sends | Backend response | Purpose |
| --- | --- | --- |
| `PING\n` | `PONG <id>\n` then closes | Application-level health probe (`probe_mode: app`) |
| `REQ <delay_ms> <bytes>\n` | Sleeps `<delay_ms>`, sends `<id>\n` + `<bytes>` zero bytes, closes | Uniform (W1) and bimodal tail-latency (W2) workloads |
| `ECHO\n<payload>` | Sends `<id>\n`, echoes raw bytes until client half-closes (`FIN`) | 10 MiB bulk SHA-256 integrity test (W3) and half-close/drain tests |

## Repository Layout

```
.
├── cmd/
│   ├── backend/        # Controlled TCP backend server
│   ├── lb/             # Load balancer binary
│   ├── loadgen/        # Workload generator (W1/W2/W3) and CSV logger
│   └── status/         # CLI table viewer polling GET /status
├── configs/
│   ├── lb.yaml         # Default Docker Compose RR config (60s idle_timeout)
│   ├── lb.idle10.yaml  # RR config with 10s idle_timeout (S3c)
│   ├── lb.lc.yaml      # Least-Connections across 4 static backend IPs
│   ├── lb.p1.yaml      # Single-backend proxy baseline (P1)
│   ├── lb.tcp.yaml     # tcp_connect probe control config (S3b)
│   └── lb.local.yaml   # Host loopback config (127.0.0.1:8091-8094)
├── deploy/
│   └── docker-compose.yml
├── docs/
│   ├── results/        # Committed summary CSV tables, markdown summary, and PNG plots
│   ├── spec.md         # Functional specification (F1-F11) and architecture constraints
│   └── viva-notes.md   # Architecture rationale and viva preparation notes
├── internal/
│   ├── backend/        # Wire protocol server
│   ├── config/         # Strict YAML loader and validator
│   ├── health/         # Active health prober
│   ├── pool/           # Backend state, counters, RR and LC selection
│   ├── proxy/          # L4 relay, dial retry, idle watchdog, accept backoff
│   └── status/         # /status JSON handler and table formatter
├── scripts/            # Failure injection, performance matrix, FD leak check, plots
├── Dockerfile
└── go.mod
```

## Prerequisites

- Go 1.26 (`go version`)
- Docker Engine and Docker Compose plugin (`docker compose version`, working without `sudo`)
- Python 3 with `pandas` and `matplotlib` (for `scripts/analyze.py` and `scripts/s3c_helper.py`)

## Quick Start

### With Docker Compose

Build the static binaries (`backend`, `lb`, `status`, `loadgen`) and start the 4 backends + load balancer on subnet `172.30.0.0/24`:

```bash
docker compose -f deploy/docker-compose.yml up -d --build
sleep 2
go run ./cmd/status
```

Run a 400-request sequential Round-Robin check and a 10 MiB W3 SHA-256 echo inside the Compose network (`lbnet`):

```bash
docker compose -f deploy/docker-compose.yml run --rm loadgen -mode RR -workload W1 -target 172.30.0.10:8080 -concurrency 1 -requests 400
docker compose -f deploy/docker-compose.yml run --rm loadgen -mode RR -workload W3 -target 172.30.0.10:8080 -concurrency 1 -requests 1
```

Stop and remove the project containers and network:

```bash
docker compose -f deploy/docker-compose.yml down
```

### Without Docker (Local Loopback)

Start 4 backends and the load balancer using `configs/lb.local.yaml`:

```bash
go run ./cmd/backend -listen 127.0.0.1:8091 -id backend-1 &
go run ./cmd/backend -listen 127.0.0.1:8092 -id backend-2 &
go run ./cmd/backend -listen 127.0.0.1:8093 -id backend-3 &
go run ./cmd/backend -listen 127.0.0.1:8094 -id backend-4 &
go run ./cmd/lb -config configs/lb.local.yaml &
sleep 2
go run ./cmd/status
go run ./cmd/loadgen -mode RR -workload W1 -target 127.0.0.1:8080 -concurrency 4 -requests 40
```

## Configuration Reference

Unknown YAML fields and invalid durations/addresses are rejected at startup (`internal/config/config.go`).

| Key | Default | Valid Values / Constraints | Purpose |
| --- | --- | --- | --- |
| `listen_addr` | `:8080` | `host:port` or `:port`, must differ from `status_addr` | Client-facing IPv4 TCP listener |
| `status_addr` | `:9090` | `host:port` or `:port` | HTTP listener for `GET /status` |
| `algorithm` | `round_robin` | `round_robin` or `least_conn` | Backend selection policy |
| `backends` | none (required) | Non-empty unique `host:port` entries with explicit host | Upstream backend endpoints |
| `health.inter` | `500ms` | Duration `> 0` | Fixed ticker period between health probes |
| `health.timeout` | `300ms` | Duration `> 0` and `< health.inter` | Single deadline covering probe dial + PING/PONG |
| `health.fall` | `3` | Integer `>= 1` | Consecutive failures to transition `UP -> DOWN` |
| `health.rise` | `2` | Integer `>= 1` | Consecutive successes to transition `DOWN -> UP` |
| `health.probe_mode` | `app` | `app` or `tcp_connect` | `PING\n`/`PONG ` check vs TCP handshake only |
| `connect_timeout` | `1s` | Duration `> 0` | Timeout per backend dial attempt |
| `idle_timeout` | `60s` | Duration `> 0` | Max silence across both directions before closing |
| `max_retries` | `2` | Integer `>= 0` | Extra dial attempts to untried healthy backends |

## Status Endpoint and CLI

Query raw JSON:

```bash
curl -sS http://127.0.0.1:9090/status
```

Print a formatted table once or continuously (e.g., every 1 second):

```bash
go run ./cmd/status -url http://127.0.0.1:9090/status
go run ./cmd/status -url http://127.0.0.1:9090/status -interval 1s
```

Each entry reports `address`, `healthy`, `state` (`UP`/`DOWN`), `last_change` (UTC ms), `active`, `total`, `bytes_in`, and `bytes_out`.

## Running Tests

```bash
gofmt -l .
go vet ./...
go test -race -count=3 ./...
```

## Running Experiments

Ensure the Docker Compose image is built (`docker compose -f deploy/docker-compose.yml build backend-1` or `up -d --build`) before running the experiment scripts. Raw CSVs and logs are written to `results/` (ignored by git); summary tables and plots are generated in `docs/results/`.

```bash
./scripts/run_failures.sh ALL      # Runs S1, S2, S3a, S3b, S3c, S4 (or pass one: S1..S4)
./scripts/run_matrix.sh            # Runs D0/P1/RR/LC on W1, RR/LC on W2, D0/P1 on W3 (3 repeats) + seq400
./scripts/run_leak_check.sh        # Records /proc/1/fd before load, during load, and after idle
python3 scripts/analyze.py         # Writes summary tables and PNG plots to docs/results/
```

## Measured Results

All experiments ran inside the Compose bridge network (`172.30.0.0/24`) so direct (`D0`) and proxied (`P1`, `RR`, `LC`) runs traverse the same virtual Ethernet path.

### Performance Matrix (Mean of 3 Repeats)

| Mode | Workload | Requests (OK/Total) | Throughput (req/s) | Throughput (MiB/s) | p50 (ms) | p95 (ms) | p99 (ms) |
| --- | --- | --- | --- | --- | --- | --- | --- |
| D0 | W1 (4 KB, 50 ms) | 1200 / 1200 (100%) | 312.67 | 1.23 | 51.08 | 51.75 | 52.04 |
| P1 | W1 (4 KB, 50 ms) | 1200 / 1200 (100%) | 308.54 | 1.21 | 51.63 | 53.12 | 54.27 |
| RR | W1 (4 KB, 50 ms) | 1200 / 1200 (100%) | 311.12 | 1.22 | 51.19 | 52.80 | 53.69 |
| LC | W1 (4 KB, 50 ms) | 1200 / 1200 (100%) | 310.21 | 1.22 | 51.41 | 52.58 | 53.16 |
| RR | W2 (80/20, seed=42) | 360 / 360 (100%) | 17.32 | 0.07 | 52.00 | 3839.23 | 4887.46 |
| LC | W2 (80/20, seed=42) | 360 / 360 (100%) | 17.33 | 0.07 | 51.46 | 3839.74 | 4887.13 |
| D0 | W3 (10 MiB Echo) | 24 / 24 (100%) | 117.16 | 2343.22 | 16.84 | 19.40 | 19.72 |
| P1 | W3 (10 MiB Echo) | 24 / 24 (100%) | 108.44 | 2168.71 | 18.03 | 21.45 | 22.23 |

Notes on measured behavior:
- **W1 proxy overhead**: Proxying adds ~0.1–0.6 ms at p50 (`51.08 ms` direct vs `51.19–51.63 ms` proxied). Sequential 400-request RR (`concurrency=1`) split exactly `100 / 100 / 100 / 100` across `backend-1..4`.
- **W2 RR vs LC**: Under `RR`, every backend received exactly `30.0` requests per 120-request run (`90` total across 3 runs). Under `LC`, traffic shifted away from backends holding slow 2–5 s connections (`backend-1=29.33`, `backend-2=23.67`, `backend-3=22.00`, `backend-4=45.00` mean per run). Because `internal/backend/server.go` spawns an independent goroutine per connection calling `time.Sleep` rather than queueing on a fixed worker pool, fast 50 ms requests do not suffer queueing head-of-line delay behind slow ones; consequently `p95` (~3839 ms) and `p99` (~4887 ms) match the underlying bimodal delay distribution in both modes.
- **W3 10 MiB Echo**: Every run verified exact `10,485,760`-byte length and SHA-256 digest; single-hop relay overhead at `2` concurrent streams was ~`1.19 ms` at p50 (`16.84 ms` vs `18.03 ms`).

![Latency by Mode](docs/results/latency_by_mode.png)
![RR vs LC Tail Latency on W2](docs/results/rr_vs_lc_w2_tail.png)
![Connections per Backend](docs/results/connections_per_backend.png)

### Failure Injection Scenarios

| Scenario | Probe Mode | Detection Time (ms) | Recovery Time (ms) | Requests (OK / Total) | Failed | Measured Behavior |
| --- | --- | --- | --- | --- | --- | --- |
| S1 (`docker kill` + `start`) | `app` | 1628.0 | 670.0 | 962 / 963 | 1 | 1 in-flight request failed (`eof before header`); remaining window retried cleanly |
| S2 (`network disconnect` + `connect`) | `app` | 1623.0 | 683.0 | 1014 / 1014 | 0 | `connect_timeout` retry routed around blackholed IP; max latency `6421.3 ms` |
| S3a (`docker pause` + `unpause`) | `app` | 1628.0 | 288.0 | 795 / 795 | 0 | Frozen app timed out on `PING`, marked `DOWN` in 1.63 s; pre-DOWN requests unblocked at unpause |
| S3b (`docker pause` control) | `tcp_connect` | n/a | n/a | 646 / 651 | 5 | Kernel completed 3-way handshake; LB kept paused backend `UP`; 5 requests hit 4 s client timeout |
| S3c (`docker pause`, `idle_timeout=10s`) | `app` | 1569.0 | 574.0 | 40 / 40 (post) | 0 | `2` active sockets stayed open while `DOWN` (F8), closed at `9.992 s` / `9.993 s`, drain verified |
| S4 (all 4 backends `kill` + `start`) | `app` | 1600.0 | 1468.0 | 680 / 95014 | 94334 | All 4 `DOWN` -> immediate fail-closed (`eof before header` / RST), then full recovery |

![Failure Timelines](docs/results/failure_timelines.png)

### File Descriptor Leak Check

Measured via `docker exec lb ls -1 /proc/1/fd | wc -l` and `/status`:

| Phase | Open FDs | Active Connections | Healthy Backends |
| --- | --- | --- | --- |
| `before_load` | 8 | 0 | 4 |
| `during_load` | 58 | 28 | 4 |
| `after_idle` | 8 | 0 | 4 |

## Design Decisions and Known Limitations

- **Static IPs in Compose (`172.30.0.10`–`172.30.0.14`)**: Docker embedded DNS drops container hostnames on `docker network disconnect` and `docker kill`, turning network faults into immediate DNS errors (`NXDOMAIN`). Static IPs ensure tests exercise real Layer 4 TCP timeouts and retries.
- **Explicit 32 KiB `Read`/`Write` loop over `io.Copy`**: On Linux, `io.Copy` between two `*net.TCPConn` sockets uses `splice(2)` internally, which prevents live per-chunk byte updates and shared bidirectional idle tracking. An explicit buffer loop updates `bytes_in`/`bytes_out` live and refreshes a monotonic `lastActivity` atomic timestamp on every chunk.
- **Shared monotonic idle watchdog**: Closing sockets via `SetReadDeadline` alone breaks long one-way transfers and misses blocked `Write` calls. A single watchdog goroutine compares `time.Since(start) - lastActivity` against `idle_timeout` and closes both sockets once silence occurs in both directions.
- **Pre-forwarding retry limit**: Dial retries (`max_retries`) only execute in `dialWithRetries` before reading any client bytes. Once a TCP connection to a backend is established and forwarding starts, the LB never replays buffered data (F6/F8).
- **Known limitations**: IPv4 TCP only (no TLS, HTTP routing, sticky sessions, weights, or queueing); backends must speak `PING\n` / `PONG ` when `probe_mode: app` is enabled (`tcp_connect` works with arbitrary TCP services but cannot detect frozen processes); `cmd/lb` waits up to a 3 s drain grace period on `SIGINT`/`SIGTERM` before exiting so `docker compose down` does not block for a full 60 s idle timeout.
