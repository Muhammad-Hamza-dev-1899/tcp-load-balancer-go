# Approved Scope vs Delivered System

This compares the approved scope in
[`EE347_Submission_1_TCP_Load_Balancer_Muhamnmad_Hamza_+_Shunzab_Asad.pdf`](EE347_Submission_1_TCP_Load_Balancer_Muhamnmad_Hamza_+_Shunzab_Asad.pdf)
(Submission 1, 26 October 2026) with what this repository implements and measures. Numbers are means of 5 runs; see the technical report ([report/technical_report.pdf](report/technical_report.pdf)) for the full analysis.

## 1. Compulsory Features (Section 4.1): All Met

| ID | Approved acceptance criterion | Evidence |
| --- | --- | --- |
| F1 | Bidirectional relay, FIN passed on as write-side shutdown, 10 MB echo matches SHA-256 | `internal/proxy/relay.go` (`CloseWrite`), `relay_test.go`; packet capture shows the FIN relayed while the echo keeps flowing; 1,200 echoes, 0 mismatches |
| F2 | One goroutine pair per connection; 100 simultaneous clients complete correctly | Hold test: 100 / 100 open at once (25 per backend), LB FDs 8 → 208 → 8 |
| F3 | Round-robin over healthy backends, 400 sequential → 100 ± 1 each | Exactly 100 / 100 / 100 / 100 |
| F4 | Least-connections, decrement exactly once, counters 0 when idle | `pool_test.go`, `balance_test.go`; `active = 0` after every run |
| F5 | Fixed-period app-level probe, fall/rise, timestamped state log | Detection ≤ 1.68 s over 45 runs (bound 1.8 s) |
| F6 | Never select DOWN, ≤ 2 retries before forwarding, no replay, fail closed | 39 failure runs checked: 0 requests served by a DOWN backend; S4 fail closed with RST (capture) |
| F7 | connect / idle / probe timeouts, no leaks | FDs and active counts back to baseline after every run |
| F8 | Existing connections not migrated or replayed; DOWN does not force-close | S3c: 2 connections stayed open while DOWN, closed by 10 s idle timeout; drain verified |
| F9 | `/status` JSON + CLI table | `internal/status`, `cmd/status` |
| F10 | YAML config, invalid config rejected | `KnownFields(true)`, `config_test.go` |
| F11 | Controlled backend, load generator with CSV, analysis scripts | `cmd/backend`, `cmd/loadgen`, `scripts/` |

## 2. Measurable Objectives (Section 3.3): All Met

| ID | Target | Measured |
| --- | --- | --- |
| O1 | 100 % SHA-256 match, payloads 1 KB–10 MB | 1 KiB / 64 KiB / 1 MiB / 10 MiB: 1,120 echoes + 80 matrix echoes, 0 mismatches |
| O2 | ≥ 100 simultaneous clients, no unexpected failures | 100 held at once; 60 sweep runs at 25 / 50 / 100 clients, 0 failures |
| O3 | RR counts differ by ≤ 1 | 100 / 100 / 100 / 100 |
| O4 | LC picks minimum; counters return to 0 | Unit tests + `/status` |
| O5 | Detection ≤ 2 s | Mean 1.44–1.60 s, max 1.68 s |
| O6 | ≥ 99 % success during detection window | Crash 99.9 %, unreachable 100 %, frozen 100 % |
| O7 | Re-admitted after rise = 2 | Recovery 0.51–1.02 s |
| O8 | Existing-connection outcome measured | Crash: 1 in-flight request lost per run, not replayed; disconnect: stalled request completed after reconnect; pause: closed by idle timeout |
| O9 | No FD / counter leaks | 8 → 64 → 8 and 8 → 208 → 8 |
| O10 | Proxy overhead vs direct | W1 p50 +1.1–1.3 ms; 10 MiB echo +5.4 ms, −32 % throughput |

## 3. Evaluation Plan (Section 7)

The scenarios were renumbered during implementation. The mapping:

| Approved scenario | Delivered as | Status |
| --- | --- | --- |
| S1 Normal operation, D0 / P1 / RR / LC at 25 / 50 / 100 clients, W1 and W3 | `run_matrix.sh` + `run_concurrency.sh` | Met |
| S2 Changed load: W2 RR vs LC, 100-connection burst, one backend +200 ms | `run_changed_load.sh` (W2 timeline, backend-4 +200 ms) + 100-connection hold test | Met |
| S3a Crash | Failure S1 | Met (renamed) |
| S3b Unreachable | Failure S2 | Met (renamed) |
| S3c Frozen app + connect-only control | Failure S3a + S3b | Met (renamed) |
| Existing connections (inside S3 in the plan) | Failure S3c | Met |
| S4 All down, then start one | Failure S4 (backend-1 restarted alone) | Met |
| Failure scenarios for RR **and** LC | `run_failure_repeats.sh` (S3c under RR only: it tests a policy that does not depend on the algorithm) | Met |
| 5 repeats per configuration | Every script defaults to `REPEATS=5` | Met |
| Resource use (`docker stats`) | `run_resources.sh` | Met |
| Figure A latency by mode | `latency_by_mode.png` | Met |
| Figure B connections per backend | `connections_per_backend.png`, `slow_backend.png` | Met |
| Figure C active connections over time under W2 | `w2_active_timeline.png` | Met |
| Figure D failover timeline | `failure_timelines.png`, `failure_detection_recovery.png` | Met |
| Figure E annotated capture | `docs/results/capture/` | Met |
| Table 2 coefficient of variation | `distribution_cv.csv` | Met |
| Request sizes 1–64 KB | `run_sizes.sh` (W1 replies 1 / 16 / 64 KiB) | Met |
| `tc netem` delay (optional) | Not done; the slow backend uses an application delay instead (as the plan's fallback allowed) | Optional |

## 4. Optional Extensions (Section 4.2)

Weighted balancing and connection limits with backpressure are not implemented in this branch.

## 5. Additions Beyond the Approved Scope

- `probe_mode: tcp_connect` as a selectable option.
- One shared idle watchdog per connection instead of per-direction deadlines.
- Static container IPs, so faults show up as TCP timeouts rather than DNS errors.
- 3 s drain on `SIGINT` / `SIGTERM`; accept-error backoff.
- `-extra-delay` on the backend and `-bytes` on the load generator.

## 6. Reconciled Items

1. **Individual contributions.** Submission 1 initially assigned the relay, retry, status endpoint, Docker Compose, backend, failure scripts and Wireshark work to Shunzab Asad and the config, pool, health checker, load generator and analysis scripts to Muhammad Hamza. During implementation, tasks were reallocated between both members; because commits were pushed from a single workstation under one Git account, the actual split is documented in Section 11 of the technical report (`docs/report/technical_report.html` / `.pdf`) and in `README.md`.
2. **Timeline.** Submission 1 planned implementation from 27 October to 15 December; actual implementation, failure testing, and 5-repeat experiments were completed in December.
