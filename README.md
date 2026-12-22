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

`cmd/backend -extra-delay 200ms` adds a fixed delay to every `REQ` (not to `PING` or `ECHO`), so one backend can be made slower while it still passes health checks. `cmd/loadgen -bytes N` sets the reply size for W1/W2 (default 4096) or the echo size for W3 (default 10 MiB).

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
│   ├── lb.lc.tcp.yaml  # tcp_connect control under least-connections
│   └── lb.local.yaml   # Host loopback config (127.0.0.1:8091-8094)
├── deploy/
│   └── docker-compose.yml
├── docs/
│   ├── results/        # Committed summary CSV tables, markdown summaries, PNG plots, and packet capture
│   ├── report/         # Technical report (HTML, PDF, DOCX), architecture diagram, demo video
│   ├── EE347_Submission_1_*.pdf  # Approved scope (Submission 1)
│   ├── scope-comparison.md       # Approved scope vs delivered system
│   └── spec.md         # Functional specification (F1-F11) and architecture constraints
├── internal/
│   ├── backend/        # Wire protocol server
│   ├── config/         # Strict YAML loader and validator
│   ├── health/         # Active health prober
│   ├── pool/           # Backend state, counters, RR and LC selection
│   ├── proxy/          # L4 relay, dial retry, idle watchdog, accept backoff
│   └── status/         # /status JSON handler and table formatter
├── scripts/            # Experiments, analysis, live demo and its recorder
├── Dockerfile
├── TCP load balancer with health checks and failover.pptx  # Presentation deck (45 slides)
├── go.mod
└── go.sum
```

## Prerequisites

- Go 1.26 (`go version`)
- Docker Engine and Docker Compose plugin (`docker compose version`, working without `sudo`)
- Python 3 with `pandas` and `matplotlib` (for `scripts/analyze.py`, `scripts/analyze_concurrency.py`, `scripts/analyze_extra.py`); `Pillow` and `ffmpeg` are optional for `scripts/record_demo.py`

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

## Demonstration

`scripts/run_demo.sh` runs the whole demonstration in about 70 seconds: start-up, normal traffic, SHA-256 integrity, a crash, recovery, a frozen backend, a total outage, and round-robin vs least-connections with one slow backend.

```bash
STEP=1 ./scripts/run_demo.sh     # waits for Enter before each part
```

Run `bin/status -interval 500ms` and `docker logs -f lb 2>&1 | grep health` in two other terminals (part 8 replaces the `lb` container, so restart the log command there). A recording of a real run is in [docs/report/demo.mp4](docs/report/demo.mp4) (about 8 minutes, no sound): it pauses to explain the three terminals, every command and every result on screen. `python3 scripts/record_demo.py` makes a new one (needs `ffmpeg` and Pillow); it first runs `docker compose down` on this project's stack. Add `--render-only` to redraw the last recording, for example after editing the captions in `scripts/demo_narration.py`.

## Deliverables and Documentation

- **Presentation deck (PowerPoint)**: [TCP load balancer with health checks and failover.pptx](TCP%20load%20balancer%20with%20health%20checks%20and%20failover.pptx) (45 slides with speaker notes)
- **Technical report**: [docs/report/technical_report.pdf](docs/report/technical_report.pdf) ([DOCX](docs/report/technical_report.docx), [HTML](docs/report/technical_report.html))
- **Approved scope (Submission 1)**: [docs/EE347_Submission_1_TCP_Load_Balancer_Muhamnmad_Hamza_+_Shunzab_Asad.pdf](docs/EE347_Submission_1_TCP_Load_Balancer_Muhamnmad_Hamza_+_Shunzab_Asad.pdf)
- **Scope comparison and specification**: [docs/scope-comparison.md](docs/scope-comparison.md) and [docs/spec.md](docs/spec.md)
- **Demo recording**: [docs/report/demo.mp4](docs/report/demo.mp4)

## Running Experiments

Ensure the Docker Compose image is built (`docker compose -f deploy/docker-compose.yml build backend-1` or `up -d --build`) before running the experiment scripts. Raw CSVs and logs are written to `results/` (ignored by git); summary tables and plots are generated in `docs/results/`.

Run everything (about 45 minutes) and rebuild every table and plot:

```bash
./scripts/run_all.sh
```

Or run the pieces individually. Every script defaults to 5 repeats, as in the approved plan (override with `REPEATS=N`):

```bash
./scripts/run_matrix.sh            # D0/P1/RR/LC on W1, RR/LC on W2, D0/P1 on W3 + 400 sequential RR
./scripts/run_concurrency.sh       # D0/P1/RR/LC at 25/50/100 clients + 100 connections held open at once
./scripts/run_changed_load.sh      # W2 active-connection timeline + backend-4 slowed by 200 ms (RR vs LC)
./scripts/run_sizes.sh             # SHA-256 echo at 1 KiB/64 KiB/1 MiB/10 MiB (D0 vs P1) + W1 replies 1-64 KiB
./scripts/run_failure_repeats.sh   # All failure scenarios under RR and LC (results/failures/<algo>_r<N>/)
./scripts/run_failures.sh ALL      # One pass of S1, S2, S3a, S3b, S3c, S4 (ALGO=rr|lc, OUT=results/...)
./scripts/run_leak_check.sh        # /proc/1/fd before load, during load, and after idle
./scripts/run_resources.sh         # LB CPU and memory via docker stats (idle, W1 x100 clients, W3)
./scripts/run_capture.sh           # Packet capture on the bridge -> docs/results/capture/ (needs dumpcap)
python3 scripts/analyze.py              # Matrix, single failure run, leak check -> docs/results/summary.md + plots
python3 scripts/analyze_concurrency.py  # Concurrency -> docs/results/concurrency.md + latency_vs_concurrency.png
python3 scripts/analyze_extra.py        # Failure repeats, changed load, sizes, resources -> docs/results/experiments_extra.md + plots
```

Notes:
- The concurrency, status-polling and capture helpers connect to `127.0.0.1:8080`/`:9090` on the host, so the Compose stack must publish those ports (it does by default).
- `run_capture.sh` uses `dumpcap` (installed with Wireshark). On Linux, add your user to the `wireshark` group so it can capture without `sudo`.
- `run_changed_load.sh` slows backend-4 by recreating it with `B4_EXTRA_DELAY=200ms` (see `deploy/docker-compose.yml`) and restores it when it exits. Any backend can be slowed manually the same way, e.g. `B2_EXTRA_DELAY=300ms docker compose -f deploy/docker-compose.yml up -d backend-2`.

### Scenario Names vs the Approved Scope

The failure scenarios were renumbered during implementation. Submission 1 used S1 = normal operation, S2 = changed load and S3a/b/c = crash/unreachable/frozen. The mapping:

| This repository | Submission 1 (approved scope) |
| --- | --- |
| Performance matrix + concurrency sweep | S1 Normal operation |
| W2 timeline + slow backend-4 (`run_changed_load.sh`) + 100-connection hold test | S2 Changed load |
| Failure S1 (`docker kill`) | S3a Crash |
| Failure S2 (`docker network disconnect`) | S3b Unreachable |
| Failure S3a / S3b (`docker pause`, app vs `tcp_connect` probe) | S3c Frozen application + connect-only control |
| Failure S3c (existing connections, `idle_timeout=10s`) | Existing-connection policy (F8 / O8), planned inside S3 |
| Failure S4 (all 4 down, then backend-1 restarted alone) | S4 All backends down, then start one |

The full feature-by-feature comparison is in [docs/scope-comparison.md](docs/scope-comparison.md).

## Measured Results

All experiments ran inside the Compose bridge network (`172.30.0.0/24`) on one laptop (Intel i5-13420H, 12 logical CPUs, 14 GiB RAM), so direct (`D0`) and proxied (`P1`, `RR`, `LC`) runs traverse the same virtual Ethernet path. Every configuration was run 5 times; tables show means. The full analysis is in the technical report ([docs/report/technical_report.pdf](docs/report/technical_report.pdf)), and the raw summary tables are in [docs/results/summary.md](docs/results/summary.md), [docs/results/concurrency.md](docs/results/concurrency.md), and [docs/results/experiments_extra.md](docs/results/experiments_extra.md).

### Performance Matrix (Mean of 5 Repeats)

| Mode | Workload | Requests (OK/Total) | Throughput (req/s) | Throughput (MiB/s) | p50 (ms) | p95 (ms) | p99 (ms) |
| --- | --- | --- | --- | --- | --- | --- | --- |
| D0 | W1 (4 KB, 50 ms) | 2000 / 2000 | 304.91 | 1.20 | 52.05 | 54.00 | 54.80 |
| P1 | W1 (4 KB, 50 ms) | 2000 / 2000 | 296.34 | 1.16 | 53.39 | 56.21 | 59.89 |
| RR | W1 (4 KB, 50 ms) | 2000 / 2000 | 296.35 | 1.16 | 53.20 | 56.82 | 58.80 |
| LC | W1 (4 KB, 50 ms) | 2000 / 2000 | 297.15 | 1.17 | 53.15 | 56.22 | 57.82 |
| RR | W2 (80/20, seed=42) | 600 / 600 | 17.30 | 0.07 | 53.78 | 3841.65 | 4888.25 |
| LC | W2 (80/20, seed=42) | 600 / 600 | 17.30 | 0.07 | 53.66 | 3841.31 | 4889.22 |
| D0 | W3 (10 MiB Echo) | 40 / 40 | 162.60 | 3251.92 | 11.86 | 14.17 | 14.56 |
| P1 | W3 (10 MiB Echo) | 40 / 40 | 110.73 | 2214.56 | 17.25 | 22.30 | 22.82 |

- **Proxy overhead**: about +1.1–1.3 ms at p50 for W1. For 10 MiB echoes it is +5.4 ms and −32 % throughput, because every byte is copied through user space in each direction. 400 sequential RR requests split exactly `100 / 100 / 100 / 100`.
- **W2 RR vs LC**: the latency percentiles are the same, because each backend connection sleeps in its own goroutine and nothing queues. LC deliberately serves unequal counts (coefficient of variation 15.5 % vs 0 %) to keep active connections level; see the timeline below.

![Latency by Mode](docs/results/latency_by_mode.png)

### Concurrency: 100 Simultaneous Connections (F2 / O2)

`scripts/hold100_helper.py` releases 100 client threads from one barrier. Each sends `REQ 3000 4096`, so all 100 connections stay open for 3 s while `/status` and `/proc/1/fd` inside the LB container are sampled.

| Mode | Clients OK / Total | Peak Active (total, per backend) | LB Open FDs (before / peak / after) | Active After | Connect Window |
| --- | --- | --- | --- | --- | --- |
| RR | 100 / 100 | 100 (25 / 25 / 25 / 25) | 8 / 208 / 8 | 0 | 7 ms |
| LC | 100 / 100 | 100 (25 / 25 / 25 / 25) | 8 / 208 / 8 | 0 | 18 ms |

208 = the idle 8 plus exactly 2 sockets per relayed connection. Both counters return to baseline.

### Concurrency Sweep: W1 at 25 / 50 / 100 Clients (5 Repeats, 400 Requests per Run)

| Clients | D0 req/s | RR req/s | LC req/s | P1 req/s | D0 p99 (ms) | RR p99 | LC p99 | P1 p99 |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| 25 | 482 | 476 | 478 | 476 | 53.5 | 59.0 | 60.2 | 58.1 |
| 50 | 969 | 914 | 922 | 915 | 53.0 | 64.7 | 61.2 | 63.4 |
| 100 | 1852 | 1727 | 1696 | 1684 | 60.8 | 70.2 | 73.7 | 73.8 |

All 60 runs completed 400 / 400. The median stays within 1.7 ms of direct access; at 100 clients the proxied p99 is 9–13 ms higher and throughput 7–9 % lower, because the load generator, LB and backends share one CPU.

![Latency and Throughput vs Concurrent Clients](docs/results/latency_vs_concurrency.png)

### Changed Load: One Slow Backend and the W2 Timeline

`run_changed_load.sh` slows backend-4 by +200 ms per request (W1, 20 clients), and separately polls `/status` every 200 ms during W2.

| Experiment | Mode | req/s | Mean (ms) | p50 (ms) | p95 (ms) | Requests per backend (1/2/3/4) | Active spread |
| --- | --- | --- | --- | --- | --- | --- | --- |
| backend-4 +200 ms | RR | 180.9 | 102.7 | 52.9 | 253.2 | 100 / 100 / 100 / 100 | 9.53 |
| backend-4 +200 ms | LC | 261.9 | 67.9 | 52.4 | 252.1 | 122.0 / 124.4 / 123.2 / **30.4** | 0.97 |
| W2, equal backends | RR | 17.30 | 712.0 | 53.2 | 3840.6 | 30 / 30 / 30 / 30 | 2.85 |
| W2, equal backends | LC | 17.31 | 712.3 | 53.4 | 3840.8 | 28.2 / 32.4 / 29.6 / 29.8 | 1.10 |

With one slow backend, LC sends it only 7.6 % of requests (RR: 25 %). That gives **+45 % throughput and −34 % mean latency**. The p95 is unchanged because 7.6 % of requests still land on the slow backend. "Active spread" is the mean gap between the most and least active backend across `/status` samples.

![One Slow Backend](docs/results/slow_backend.png)
![W2 Active Connections Timeline](docs/results/w2_active_timeline.png)

### Payload Sizes and Integrity (O1)

| Echo Size | Echoes (D0 + P1) | SHA-256 Mismatches | D0 p50 (ms) | P1 p50 (ms) | D0 MiB/s | P1 MiB/s |
| --- | --- | --- | --- | --- | --- | --- |
| 1 KiB | 400 | 0 | 0.52 | 1.46 | 10.4 | 3.6 |
| 64 KiB | 400 | 0 | 1.31 | 1.59 | 221 | 205 |
| 1 MiB | 160 | 0 | 2.55 | 4.03 | 1665 | 1228 |
| 10 MiB | 160 | 0 | 12.90 | 19.99 | 3015 | 2034 |

W1 replies of 1, 16 and 64 KiB through RR were 6,000 / 6,000 correct.

![Payload Sizes](docs/results/payload_sizes.png)

### Failure Injection (5 Runs Each, RR and LC)

| Scenario | Algo | Detection ms (mean ± std, max) | Recovery ms | OK / Total | Served by DOWN Backend |
| --- | --- | --- | --- | --- | --- |
| S1 `docker kill` | RR | 1444 ± 303, 1593 | 1024 | 4787 / 4792 | 0 |
| S1 `docker kill` | LC | 1594 ± 32, 1637 | 776 | 5183 / 5188 | 0 |
| S2 `network disconnect` | RR | 1473 ± 256, 1602 | 980 | 5010 / 5010 | 0 |
| S2 `network disconnect` | LC | 1523 ± 180, 1639 | 797 | 5534 / 5534 | 0 |
| S3a `docker pause` (app probe) | RR | 1524 ± 136, 1621 | 688 | 3834 / 3834 | 0 |
| S3a `docker pause` (app probe) | LC | 1593 ± 24, 1632 | 512 | 5588 / 5588 | 0 |
| S3b `docker pause` (`tcp_connect` control) | RR | never detected | – | 3123 / 3150 | – |
| S3b `docker pause` (`tcp_connect` control) | LC | never detected | – | 5373 / 5382 | – |
| S3c existing connections, `idle_timeout=10s` | RR | 1540 ± 8, 1550 | 543 | 200 / 200 (post) | – |
| S4 all 4 killed, backend-1 restarted alone | RR | 1499 ± 264, 1637 | 828 | fail closed | 0 |
| S4 all 4 killed, backend-1 restarted alone | LC | 1603 ± 47, 1676 | 784 | fail closed | 0 |

- Every detected failure was marked DOWN within **1.68 s** (bound: 1.8 s). In all 39 runs where the check could be computed (S1, S2, S3a, S4), no request was served by a backend between its DOWN and UP entries.
- S1: the only failures were one in-flight request per run, already on the killed backend (no replay). Other requests to the dead backend were retried elsewhere after the 1 s connect timeout.
- S2: no failures. The one request already established on the disconnected backend stalled about 6.4 s and then completed after reconnection.
- S3b: with a connect-only probe the paused backend stayed UP, and 27 (RR) / 9 (LC) requests hit the 4 s client timeout. LC suffers fewer because stuck connections raise the backend's active count.
- S3c: 2 idle connections stayed open while DOWN (F8) and were closed by the idle timeout at 9.99 s; a connection unpaused before the timeout drained normally.
- S4: connections are accepted and reset immediately while all backends are DOWN (about 150,000 fast rejections per 4.7 s outage from 4 closed-loop workers). Service resumed about 0.8 s after backend-1 alone restarted.

![Detection and Recovery](docs/results/failure_detection_recovery.png)
![Failure Timelines](docs/results/failure_timelines.png)

### Packet Capture

`docs/results/capture/lb_demo.pcapng` (open in Wireshark), annotated in [docs/results/capture/README.md](docs/results/capture/README.md). It shows the PING/PONG probe connection, the client→LB handshake followed by a separate LB→backend connection, FIN relayed with the echo still flowing back (half-close), RST and then timeouts after `docker kill`, and the RST to a client when every backend is DOWN.

### Resource Use and File Descriptor Leak Check

| Phase | LB CPU % (mean / max) | LB Memory MiB (mean / max) |
| --- | --- | --- |
| Idle (probing 4 backends) | 1.3 / 1.4 | 5.0 / 5.2 |
| W1, 100 concurrent clients | 149 / 270 | 27.3 / 28.9 |
| W3 10 MiB echo, 4 streams | 358 / 407 | 21.6 / 24.9 |
| Idle after load | 1.0 / 1.2 | 16.9 / 17.8 |

| Phase | Open FDs | Active Connections | Healthy Backends |
| --- | --- | --- | --- |
| `before_load` | 8 | 0 | 4 |
| `during_load` | 64 | 28 | 4 |
| `after_idle` | 8 | 0 | 4 |

CPU is per core. Memory after load stays above idle because the Go runtime keeps freed heap for reuse; descriptors and active counts return to baseline, so nothing leaks.

## Design Decisions and Known Limitations

- **Static IPs in Compose (`172.30.0.10`–`172.30.0.14`)**: Docker embedded DNS drops container hostnames on `docker network disconnect` and `docker kill`, turning network faults into immediate DNS errors (`NXDOMAIN`). Static IPs ensure tests exercise real Layer 4 TCP timeouts and retries.
- **Explicit 32 KiB `Read`/`Write` loop over `io.Copy`**: On Linux, `io.Copy` between two `*net.TCPConn` sockets uses `splice(2)` internally, which prevents live per-chunk byte updates and shared bidirectional idle tracking. An explicit buffer loop updates `bytes_in`/`bytes_out` live and refreshes a monotonic `lastActivity` atomic timestamp on every chunk.
- **Shared monotonic idle watchdog**: Closing sockets via `SetReadDeadline` alone breaks long one-way transfers and misses blocked `Write` calls. A single watchdog goroutine compares `time.Since(start) - lastActivity` against `idle_timeout` and closes both sockets once silence occurs in both directions.
- **Pre-forwarding retry limit**: Dial retries (`max_retries`) only execute in `dialWithRetries` before reading any client bytes. Once a TCP connection to a backend is established and forwarding starts, the LB never replays buffered data (F6/F8).
- **Single-host testbed**: the load generator, LB and backends share one machine's CPU, and the Docker bridge adds almost no delay, so absolute latencies are lower and tail effects from CPU contention larger than on a real network.
- **Known limitations**: IPv4 TCP only (no TLS, HTTP routing, sticky sessions, weights, or queueing); backends must speak `PING\n` / `PONG ` when `probe_mode: app` is enabled (`tcp_connect` works with arbitrary TCP services but cannot detect frozen processes); `cmd/lb` waits up to a 3 s drain grace period on `SIGINT`/`SIGTERM` before exiting so `docker compose down` does not block for a full 60 s idle timeout.

## Group Members and Contributions

Submission 1 (Section 8.2) defined the initial plan below; during implementation, modules and evaluation tasks were reallocated as shown in the actual contributions column (also documented in Section 11 of [docs/report/technical_report.pdf](docs/report/technical_report.pdf)).

| Member | Planned responsibilities (Submission 1) | Actual contributions |
| --- | --- | --- |
| Muhammad Hamza (546261) | Architecture and configuration, round-robin and least-connections selection, connection accounting, health checker and state machine, load generator, analysis scripts and plots | TCP relay engine (`internal/proxy/relay.go`: 32 KiB copy loop, `CloseWrite()` half-close, `dialWithRetries`/fail-closed, accept backoff, shared idle watchdog); YAML config loader/validator (`internal/config`, `configs/*.yaml`) and `cmd/lb` graceful drain; controlled backend (`internal/backend`, `cmd/backend`), `Dockerfile` and static-IP `deploy/docker-compose.yml`; experiment, failure-injection, leak/resource and packet-capture scripts (`scripts/run_*.sh`, `hold100_helper.py`, `s3c_helper.py`, `status_poller.py`) and Wireshark annotation (`docs/results/capture/README.md`); `docs/spec.md` and `docs/scope-comparison.md` |
| Shunzab Asad (546167) | TCP relay engine, connect-retry and failover, status endpoint and viewer, Docker Compose and controlled backend, failure-injection scripts, Wireshark captures and analysis | Thread-safe backend pool, RR/LC selection and atomic counters (`internal/pool`); fixed-ticker active health checker (`internal/health`: `app` and `tcp_connect` probes, `fall`/`rise` hysteresis); `/status` JSON endpoint and CLI table viewer (`internal/status`, `cmd/status`); workload generator (`cmd/loadgen`: W1/W2/W3, SHA-256 verification, CSV logging); race-detector integration/unit tests (`internal/proxy/*_test.go`, `health_test.go`, `pool_test.go`) and `run_all.sh`/`common.sh`; Python analysis and plotting pipeline (`scripts/analyze*.py`); demo automation (`run_demo.sh`, `record_demo.py`, `demo.mp4`) |
| Both | Design decisions, integration, cross-review, experiments, report, README and demo | Architecture and protocol design decisions, end-to-end Docker integration, cross-review of all Go packages (including `config`, `backend`, `loadgen`, and `status` unit tests) and scripts, 5-repeat experiment execution, presentation deck (`TCP load balancer with health checks and failover.pptx`), technical report, and `README.md` |

## Third-Party Components

Everything under `cmd/`, `internal/`, `scripts/`, `configs/`, `deploy/` and the `Dockerfile` was written by the project group. The following external components are used but not written by us:

| Component | Version | Used For | Where |
| --- | --- | --- | --- |
| Go standard library (`net`, `sync`, `sync/atomic`, `time`, `context`, `encoding/json`, `net/http`, `crypto/sha256`) | Go 1.26 | Sockets, concurrency, timers, `/status` HTTP server, SHA-256 checks | All Go packages |
| [`gopkg.in/yaml.v3`](https://pkg.go.dev/gopkg.in/yaml.v3) | v3.0.1 | Parsing the YAML config text only; validation is our own code | `internal/config/config.go` |
| Docker Engine and Docker Compose | 29.x / v5.x | Container testbed, bridge network, failure injection (`kill`, `pause`, `network disconnect`) | `Dockerfile`, `deploy/docker-compose.yml`, `scripts/*.sh` |
| `golang:1.26-alpine` and `alpine:3.21` images | as tagged | Build and runtime base images | `Dockerfile` |
| Python 3 with [pandas](https://pandas.pydata.org/) and [Matplotlib](https://matplotlib.org/) | pandas 3.0, Matplotlib 3.10 | Aggregating CSV logs, tables and plots | `scripts/analyze.py`, `scripts/analyze_concurrency.py`, `scripts/analyze_extra.py` |
| [Pillow](https://python-pillow.org/) and [FFmpeg](https://ffmpeg.org/) | optional (demo recorder) | Rendering terminal frames and encoding `docs/report/demo.mp4` | `scripts/record_demo.py` |

HAProxy and the AWS Network Load Balancer were studied as reference designs only (see References). They are not part of the system and were not run in any experiment.

## References

1. W. Eddy (Ed.), "Transmission Control Protocol (TCP)," RFC 9293, IETF, August 2022. <https://www.rfc-editor.org/rfc/rfc9293>. Used for the connection model, half-close (FIN) propagation and the refused / timed-out / frozen failure signatures.
2. HAProxy Technologies, "HAProxy Configuration Manual" (`mode tcp`, `balance roundrobin` / `leastconn`, server `check`, `inter`, `fall`, `rise`, `timeout check`). <https://docs.haproxy.org/>. Source of the probe parameters and the two scheduling algorithms.
3. Amazon Web Services, "Health checks for Network Load Balancer target groups," Elastic Load Balancing User Guide. <https://docs.aws.amazon.com/elasticloadbalancing/latest/network/target-group-health-checks.html>. Healthy-only routing and the explicit policy for existing connections; we fail closed where NLB fails open.
4. The Go Authors, "Package net," Go standard library documentation. <https://pkg.go.dev/net>. `Listen`/`Accept`, `DialTimeout`, `TCPConn.CloseWrite`, deadlines.
5. The Go Authors, "Data Race Detector." <https://go.dev/doc/articles/race_detector>. Used for `go test -race` on all shared counters and health state.
6. Linux man-pages project, "splice(2)." <https://man7.org/linux/man-pages/man2/splice.2.html>. Why `io.Copy` between two TCP sockets bypasses user space, and why the relay uses an explicit buffer loop instead.
7. Docker Inc., "Bridge network driver" and "docker container pause," Docker documentation. <https://docs.docker.com/engine/network/drivers/bridge/>, <https://docs.docker.com/reference/cli/docker/container/pause/>. Static-IP bridge testbed and the frozen-process (cgroup freezer) failure mode.
8. gopkg.in/yaml.v3 package documentation. <https://pkg.go.dev/gopkg.in/yaml.v3>. Strict decoding (`KnownFields`) used to reject unknown config keys.
