# Viva Defense Notes — Layer 4 TCP Load Balancer

Structured study guide covering every component, why each design decision exists, what fails without it, and likely viva questions with exact symbol and file references.

---

## 1. Bidirectional TCP Relay and Half-Close (`internal/proxy/relay.go`)

- **What it does:** `Relay` spawns two goroutines (`pipe`), one copying `client -> backend` and the other copying `backend -> client`, using a 32 KiB buffer per direction and `sync.WaitGroup` to wait until both finish.
- **Why it was designed that way:**
  - When one side hits `io.EOF` (peer closed its write side by sending a TCP `FIN`), `pipe` calls `dst.CloseWrite()` on `*net.TCPConn` rather than `dst.Close()`.
  - `CloseWrite()` sends a TCP `FIN` (`shutdown(SHUT_WR)`) while keeping the socket readable so the opposite direction can still finish delivering its response.
  - On any non-EOF error (reset, broken pipe, timeout), `pipe` calls `client.Close()` and `backend.Close()` so the sibling goroutine unblocks immediately instead of hanging forever.
  - Using an explicit 32 KiB `Read`/`Write` loop instead of `io.Copy` avoids Linux `splice(2)` bypassing user-space byte tracking and idle timer refreshes.
- **What breaks without it:**
  - Calling `dst.Close()` on EOF aborts bulk uploads/echoes like W3: as soon as the client finishes sending 10 MiB and calls `CloseWrite()`, the relay would close the backend socket and drop the echoed bytes still coming back.
  - Not closing both sockets on non-EOF errors leaks the sibling goroutine whenever one peer crashes or hangs.

### Likely Viva Questions

1. **Q: What happens at the TCP packet level when `CloseWrite()` is called?**
   **A:** It invokes `shutdown(fd, SHUT_WR)`, which transmits a `FIN` segment to the peer (causing `FIN_WAIT_1` -> `FIN_WAIT_2` once ACKed) while keeping the receive buffer and `Read()` open until the peer sends its own `FIN`.
2. **Q: Why does `W3` in `cmd/loadgen/main.go` (`runW3`) use a separate goroutine to write 10 MiB while reading?**
   **A:** TCP has finite kernel send/receive buffers (flow control via receive window). Writing all 10 MiB before calling `Read()` would fill both buffers and deadlock client, LB, and backend simultaneously. Concurrent read + write followed by `CloseWrite()` drains the echo continuously.
3. **Q: Why are both `client.Close()` and `backend.Close()` safe to call from both `pipe` goroutines and `watchIdle`?**
   **A:** Go's `*net.TCPConn.Close()` is thread-safe and idempotent via internal reference counting (`internal/fd`); subsequent calls simply return `net.ErrClosed`.
4. **Q: Why did `internal/backend/server.go` (`handle`) wrap `conn` in `bufio.NewReader` and then pass `r` to `io.Copy(conn, r)`?**
   **A:** `r.ReadString('\n')` reads past `"ECHO\n"` into its internal buffer when payload arrives in the same TCP segment. Reading directly from `conn` afterwards would drop those already-buffered bytes.

---

## 2. Shared Idle Timeout and Graceful Shutdown (`internal/proxy/relay.go`, `cmd/lb/main.go`)

- **What it does:** `watchIdle` monitors a monotonic `lastActivity` timestamp (`atomic.Int64` storing nanoseconds since `Relay` started). Whenever bytes are read or written in either direction, `touch()` updates `lastActivity`. If `time.Since(start) - lastActivity >= idleTimeout`, `watchIdle` closes both `client` and `backend`. In `cmd/lb/main.go`, `signal.NotifyContext` catches `SIGINT`/`SIGTERM`, shuts down `/status` (`shutdownStatus`), cancels the health checker, closes the proxy listener in `proxy.Serve`, and drains active connections up to a 3 s grace window.
- **Why it was designed that way:**
  - Using `src.SetReadDeadline` per socket fails in two opposite ways: (1) a long one-way stream (like sending a large file while the receiver stays silent) kills the silent direction's `Read()`, and (2) a blocked `Write()` when a backend is paused (`docker pause`) never triggers a read timeout.
  - Using `time.Since(start)` preserves Go's monotonic clock reading, avoiding false timeouts if NTP steps wall-clock time.
  - `watchIdle` wakes at most once per `idleTimeout` (sleeping `idleTimeout - idleFor` if activity occurred recently), avoiding per-packet `timer.Reset()` lock/channel overhead.
- **What breaks without it:**
  - Without a shared bidirectional timeout, scenario S3c (`docker pause` on a backend with open connections) leaks active connection slots (`active > 0`), file descriptors, and 3 goroutines per stuck client forever.
  - Without `Serve` backoff on temporary `Accept()` errors (`tempDelay` 5 ms -> 200 ms), hitting `EMFILE` terminates the entire LB process immediately.

### Likely Viva Questions

1. **Q: Why isn't `SetReadDeadline` enough for `idle_timeout`?**
   **A:** A one-way upload triggers `ReadDeadline` on the idle reverse socket, cutting off valid traffic; meanwhile a full kernel send buffer blocks `Write()` indefinitely, which `SetReadDeadline` does not bound.
2. **Q: What happens to `watchIdle` when a connection finishes normally before `idle_timeout`?**
   **A:** `Relay` executes `defer close(done)` after `wg.Wait()`, which immediately wakes `case <-done:` in `watchIdle` and calls `defer timer.Stop()`, leaving zero leaked goroutines (verified by `TestGoroutineCountReturnsToBaseline`).
3. **Q: Why does `proxy.Serve` use exponential backoff when `ln.Accept()` returns an error other than `net.ErrClosed`?**
   **A:** Under transient resource exhaustion (`EMFILE`), `Accept()` returns immediately in a tight loop, burning 100% CPU or crashing the LB if unchecked. Backing off from 5 ms to 200 ms keeps existing relays alive until FDs free up, exiting only on `net.ErrClosed` or `ctx.Done()`.

---

## 3. Backend Pool: Mutex vs Atomics (`internal/pool/pool.go`)

- **What it does:** `Pool` stores the slice of `*Backend` structs and selects the next healthy backend via `AcquireExcluding` (`pickRoundRobin` or `pickLeastConn`), incrementing `active` before returning. `Release` decrements `active`. `Backend` tracks `healthy` (`atomic.Bool`), `lastChange` (`atomic.Int64`), `active`, `total`, `bytesIn`, and `bytesOut` (`atomic.Int64`).
- **Why it was designed that way:**
  - `p.mu` (`sync.Mutex`) wraps **selecting a backend + incrementing `b.active`** into one indivisible step.
  - Individual counters (`active`, `total`, `bytesIn`, `bytesOut`, `healthy`, `lastChange`) use `sync/atomic` so concurrent relays update traffic live (`AddBytesIn`, `AddBytesOut`) and `/status` (`status.Collect`) reads them without locking `p.mu` or blocking connection dispatch.
  - `SetHealthy(up)` uses `b.healthy.Swap(up) != up` to update `lastChange` only on real state transitions.
- **What breaks without it:**
  - If `pickLeastConn` read `b.Active()` without holding `p.mu` across both selection and `b.active.Add(1)`, two concurrent goroutines arriving together would both see `active == 0` on `backend-1` and pile onto the same backend (TOCTOU race).
  - If `Acquire` is not paired 1:1 with `Release`, `active` drifts upward (`> 0` when idle), starving a backend permanently under `least_conn`.

### Likely Viva Questions

1. **Q: Explain the rule of thumb used here for mutex vs atomics.**
   **A:** Atomics protect a single independent variable (`bytesIn`, `active`, `healthy`). A mutex (`Pool.mu`) protects a multi-step invariant or decision that spans multiple reads/writes (`pickLeastConn` comparing all backends and updating `p.next` + `b.active`).
2. **Q: Why do all backends start `DOWN` in `pool.New`?**
   **A:** Spec F5 requires `rise` consecutive successful probes before sending client traffic to a backend, preventing a half-booted backend from failing initial client requests at LB startup.
3. **Q: Why does `pickLeastConn` still advance `p.next = (p.next + 1) % n`?**
   **A:** When multiple backends are tied at the same `active` count (e.g., all at `0`), starting the scan at a rotating `p.next` breaks ties evenly instead of dumping every tie on `backend-1`.

---

## 4. Active Health Checker and Ticker Drift (`internal/health/health.go`)

- **What it does:** `Checker.Run` spawns one goroutine per backend (`runBackend`). Each goroutine probes immediately once, then ticks at fixed period `cfg.Inter` (`500ms`) using `time.NewTicker`. In `app` mode (`probe`), it opens an IPv4 TCP connection, applies a single `deadline := time.Now().Add(cfg.Timeout)` (`300ms`) across both `DialContext` and `"PING\n"` / `"PONG "` exchange. In `tcp_connect` mode, it stops after the TCP handshake succeeds. `rise` (`2`) consecutive successes mark the backend `UP`; `fall` (`3`) consecutive failures mark it `DOWN`; any opposite result resets `streak`.
- **Why it was designed that way:**
  - `time.Ticker` schedules ticks at fixed `500ms` intervals (`0, 500, 1000, 1500 ms`), whereas `time.Sleep(inter)` after each probe would add `timeout` (`300ms`) onto every failed period (`800ms` per probe -> `2.4s` instead of `1.8s`).
  - `config.Validate()` enforces `health.timeout < health.inter` so probes finish before the next tick and cannot queue up.
  - `app` mode tests end-to-end user-space responsiveness (`PING\n` -> `PONG `), catching frozen processes (`docker pause` / `SIGSTOP`) where the OS kernel still accepts TCP handshakes (`tcp_connect` stays `UP` as demonstrated in S3b).
  - Marking a backend `DOWN` never closes active connections (`F8`), letting in-flight requests drain naturally.
- **What breaks without it:**
  - Using `time.Sleep` causes ticker drift (`2.4s+` detection instead of `~1.8s`).
  - Using `tcp_connect` alone fails S3a/S3b: a paused or deadlocked process continues accepting kernel SYNs in its listen backlog, so clients hang until timeout while the LB keeps reporting the backend `UP`.
  - Allowing `probe` to reset deadlines separately for dial, write, and read would let a probe take up to `3 * timeout`.

### Likely Viva Questions

1. **Q: Why did S3b (`probe_mode: tcp_connect`) keep `backend-2` marked `UP` when paused with `docker pause`?**
   **A:** `docker pause` freezes user-space processes via cgroup freezer (`SIGSTOP`-like), but the Linux kernel TCP/IP stack still processes incoming `SYN` packets for the open listening socket and completes the 3-way handshake. Only reading an application reply (`PING\n` -> `PONG `) exposes that the user-space handler is frozen.
2. **Q: Derive the worst-case detection time with defaults `inter=500ms`, `timeout=300ms`, `fall=3`.**
   **A:** If a backend freezes immediately after a probe succeeds at `t=0`, failure 1 runs `[500ms, 800ms]`, failure 2 `[1000ms, 1300ms]`, failure 3 `[1500ms, 1800ms]`, marking it `DOWN` at ~`1800ms`. (Measured: `1800.6 ms` in `TestDetectionWithinDefaultBudget`, `1569–1628 ms` in Docker failure runs.)
3. **Q: Why does `runBackend` not need a mutex for `up` and `streak`?**
   **A:** There is strictly one dedicated `runBackend` goroutine per backend, so `up` and `streak` have a single owner; only the resulting `SetHealthy` flip is published atomically to `Pool`.

---

## 5. Failover, Retry Safety, and Fail-Closed (`internal/proxy/relay.go`, `internal/pool/pool.go`)

- **What it does:** `handle` calls `dialWithRetries`, which loops up to `1 + maxRetries` times calling `dialOne`. `dialOne` calls `p.AcquireExcluding(tried)` and `net.DialTimeout("tcp4", b.Addr, connectTimeout)`. If dialing fails, `dialOne` releases `b` immediately via its own `handedOff` defer, records `tried[b] = true`, and tries a different healthy backend. If no reachable backend exists (all `DOWN` or retries exhausted), `handle` closes `client` immediately without accepting or forwarding bytes.
- **Why it was designed that way:**
  - Retrying strictly before reading from `client` guarantees zero replay of partial client data or non-idempotent TCP streams after forwarding begins (F6).
  - Putting `dialOne` in its own function prevents stacked `defer`s inside a loop and makes ownership binary: either `dialOne` releases `b` on failure, or `handle` owns `b` and calls `defer p.Release(b)` once.
  - Passing `tried` to `AcquireExcluding` is essential for `least_conn`: after releasing a dead backend, its `active` count is still `0`, so plain `Acquire()` could repeatedly select the same dead backend.
- **What breaks without it:**
  - Retrying after reading/forwarding client bytes would lose already-sent bytes or corrupt stateful streams.
  - Stacking `defer p.Release(b)` inside a loop or forgetting `Release` on a dial error leaks active connection counts.
  - Using Docker DNS names instead of static IPs (`172.30.0.11..14`) turns `docker network disconnect` into an instant DNS `NXDOMAIN` failure rather than testing TCP `connect_timeout` and retry behavior.

### Likely Viva Questions

1. **Q: Why is retrying safe before `Relay` starts, and unsafe once `Relay` starts?**
   **A:** Before `Relay`, no bytes have been read from the client socket or sent to any upstream backend, so switching to another backend is transparent. Once bytes leave to backend A, the client may have triggered side effects or sent unbuffered stream bytes we cannot safely reconstruct without L7 buffering.
2. **Q: What happens in S4 when all 4 backends go `DOWN`?**
   **A:** `AcquireExcluding` returns `nil` immediately, `dialWithRetries` breaks on attempt 0 without waiting `connect_timeout`, and `handle` returns so `defer client.Close()` closes the client socket right away (fail closed).

---

## 6. Status, Config, Load Generator, and `TIME_WAIT` (`internal/status`, `internal/config`, `cmd/loadgen`)

- **What it does:**
  - `internal/config`: `Parse` uses `yaml.NewDecoder` with `KnownFields(true)` and collects all validation errors via `errors.Join` (`timeout < inter`, unique `host:port`, non-zero timeouts, etc.).
  - `internal/status` + `cmd/status`: `Handler` serves `GET /status` JSON using safe atomic reads (`Collect`) and `WriteTable` formats aligned output using `text/tabwriter`.
  - `cmd/loadgen`: Runs W1/W2/W3 workloads (`delayGen` guarded by mutex for reproducible W2 seeds across RR/LC), requires exact byte count (and SHA-256 for W3) rather than trusting EOF alone, and logs per-connection metrics to CSV.
- **Why `TIME_WAIT` happens and why it is normal:**
  - The side that initiates TCP active close (sends the first `FIN` and receives the peer's `FIN`+`ACK`) enters `TIME_WAIT` for `2 * MSL` (60 s on Linux).
  - Active health probes close ephemeral probe sockets every `500ms` per backend (`8` probe connections/sec across 4 backends), and `loadgen` opens short-lived TCP connections per request.
  - Those closed sockets sit in the kernel's TCP table in `TIME_WAIT` (to catch delayed duplicate packets and prevent port-reuse corruption) without consuming process file descriptors in `/proc/<pid>/fd` — which is why `scripts/run_leak_check.sh` measured `/proc/1/fd` returning strictly from `58` back to `8` after idle.

### Likely Viva Questions

1. **Q: Why did `loadgen` fail if it got clean `EOF` with fewer than `4096` bytes?**
   **A:** When a backend is killed (`SIGKILL` via `docker kill`), the container's OS kernel closes its sockets cleanly with TCP `FIN` (or `RST`). A `FIN` looks like `io.EOF` to the client, so checking exact byte counts (and SHA-256 on W3) is mandatory to avoid miscounting truncated failures as successes.
2. **Q: Why does `/proc/<pid>/fd` return to `8` even though `ss -tan` still shows `TIME_WAIT` sockets?**
   **A:** Calling `close()` detaches the socket from the process's file descriptor table immediately (freeing the FD), while the kernel retains the lightweight TCP control block in `TIME_WAIT` until `2 * MSL` expires.
3. **Q: Why does `KnownFields(true)` matter in `internal/config/config.go`?**
   **A:** Without it, a YAML typo like `algoritm: least_conn` or `idle_timout: 10s` would be silently ignored and fall back to defaults, causing silent misbehavior in experiments.
