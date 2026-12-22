// Command loadgen runs synthetic Layer 4 TCP workloads (W1, W2, W3) against the
// load balancer or directly against a backend and writes per-connection CSV logs.
package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"math/rand"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	w12Bytes = 4096
	w3Bytes  = 10 << 20 // 10 MiB
)

type options struct {
	mode        string
	workload    string
	target      string
	concurrency int
	requests    int
	duration    time.Duration
	seed        int64
	outPath     string
	dialTimeout time.Duration
	ioTimeout   time.Duration
	bytes       int // reply size for W1/W2, echo payload size for W3
}

type record struct {
	startUTC  string
	connectMs float64
	ttfbMs    float64
	latencyMs float64
	backendID string
	bytesSent int64
	bytesRecv int64
	outcome   string
	errMsg    string
}

type summary struct {
	mode        string
	workload    string
	target      string
	concurrency int
	bytes       int
	total       int
	ok          int
	failed      int
	elapsed     time.Duration
	totalBytes  int64
	p50Ms       float64
	p95Ms       float64
	p99Ms       float64
	hasLatency  bool
	perBackend  map[string]int
	errCounts   map[string]int
}

// delayGen produces reproducible W1/W2 backend delay durations under a single
// mutex-guarded PRNG so different runs (e.g. RR vs LC) see the exact same sequence.
type delayGen struct {
	workload string
	mu       sync.Mutex
	rng      *rand.Rand
}

func newDelayGen(workload string, seed int64) *delayGen {
	return &delayGen{
		workload: workload,
		rng:      rand.New(rand.NewSource(seed)),
	}
}

func (g *delayGen) nextMs() int {
	if g.workload == "W1" {
		return 50
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.rng.Float64() < 0.80 {
		return 50
	}
	return 2000 + g.rng.Intn(3001) // uniform [2000, 5000] ms
}

func main() {
	var opts options
	flag.StringVar(&opts.mode, "mode", "RR", "experiment label: D0, P1, RR, or LC")
	flag.StringVar(&opts.workload, "workload", "W1", "workload: W1 (4KB/50ms), W2 (80/20 bimodal), or W3 (10MB echo)")
	flag.StringVar(&opts.target, "target", "", "target host:port (defaults: 127.0.0.1:8091 for D0, 127.0.0.1:8080 otherwise)")
	flag.IntVar(&opts.concurrency, "concurrency", 1, "concurrent client workers")
	flag.IntVar(&opts.requests, "requests", 0, "total requests to execute (mutually exclusive with -duration)")
	flag.DurationVar(&opts.duration, "duration", 0, "time window to issue requests (mutually exclusive with -requests)")
	flag.Int64Var(&opts.seed, "seed", 42, "PRNG seed for W2 delays and W3 payload")
	flag.StringVar(&opts.outPath, "out", "", "CSV output path ('-' for stdout)")
	flag.DurationVar(&opts.dialTimeout, "dial-timeout", 5*time.Second, "TCP connect timeout")
	flag.DurationVar(&opts.ioTimeout, "io-timeout", 60*time.Second, "per-request overall I/O deadline")
	flag.IntVar(&opts.bytes, "bytes", 0, "payload size in bytes: reply size for W1/W2 (default 4096), echo size for W3 (default 10 MiB)")
	flag.Parse()

	if err := validateOptions(&opts); err != nil {
		fmt.Fprintf(os.Stderr, "loadgen: %v\n", err)
		os.Exit(2)
	}

	records, elapsed, err := runLoad(opts)
	if err != nil {
		fmt.Fprintf(os.Stderr, "loadgen: %v\n", err)
		os.Exit(1)
	}

	if opts.outPath != "" {
		if err := writeCSV(opts.outPath, records); err != nil {
			fmt.Fprintf(os.Stderr, "write csv: %v\n", err)
			os.Exit(1)
		}
	}

	sum := summarize(opts, records, elapsed)
	summaryOut := os.Stdout
	if opts.outPath == "-" {
		summaryOut = os.Stderr
	}
	printSummary(summaryOut, sum)
}

func validateOptions(opts *options) error {
	opts.mode = strings.ToUpper(strings.TrimSpace(opts.mode))
	switch opts.mode {
	case "D0", "P1", "RR", "LC":
	default:
		return fmt.Errorf("invalid -mode %q (want D0, P1, RR, or LC)", opts.mode)
	}

	opts.workload = strings.ToUpper(strings.TrimSpace(opts.workload))
	switch opts.workload {
	case "W1", "W2", "W3":
	default:
		return fmt.Errorf("invalid -workload %q (want W1, W2, or W3)", opts.workload)
	}

	if opts.target == "" {
		if opts.mode == "D0" {
			opts.target = "127.0.0.1:8091"
		} else {
			opts.target = "127.0.0.1:8080"
		}
	}
	if opts.concurrency < 1 {
		return errors.New("-concurrency must be >= 1")
	}
	if opts.requests < 0 || opts.duration < 0 {
		return errors.New("-requests and -duration must be >= 0")
	}
	if opts.requests > 0 && opts.duration > 0 {
		return errors.New("specify either -requests or -duration, not both")
	}
	if opts.requests == 0 && opts.duration == 0 {
		opts.requests = 100
	}
	if opts.bytes < 0 {
		return errors.New("-bytes must be >= 0")
	}
	if opts.bytes == 0 {
		opts.bytes = w12Bytes
		if opts.workload == "W3" {
			opts.bytes = w3Bytes
		}
	}
	return nil
}

func runLoad(opts options) ([]record, time.Duration, error) {
	var w3Payload []byte
	var w3Hash [32]byte
	if opts.workload == "W3" {
		size := opts.bytes
		if size == 0 {
			size = w3Bytes
		}
		w3Payload = make([]byte, size)
		rng := rand.New(rand.NewSource(opts.seed))
		if _, err := rng.Read(w3Payload); err != nil {
			return nil, 0, err
		}
		w3Hash = sha256.Sum256(w3Payload)
	}

	delays := newDelayGen(opts.workload, opts.seed)

	var (
		mu      sync.Mutex
		records []record
		issued  atomic.Int64
	)
	if opts.requests > 0 {
		records = make([]record, 0, opts.requests)
	}

	start := time.Now()
	var endTime time.Time
	if opts.duration > 0 {
		endTime = start.Add(opts.duration)
	}

	var wg sync.WaitGroup
	for w := 0; w < opts.concurrency; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var local []record
			for {
				if opts.requests > 0 {
					if int(issued.Add(1)) > opts.requests {
						break
					}
				} else if !time.Now().Before(endTime) {
					break
				}

				var rec record
				if opts.workload == "W3" {
					rec = runW3(opts.target, opts.dialTimeout, opts.ioTimeout, w3Payload, w3Hash)
				} else {
					rec = runReq(opts.target, opts.dialTimeout, opts.ioTimeout, delays.nextMs(), replyBytes(opts))
				}
				local = append(local, rec)
			}
			mu.Lock()
			records = append(records, local...)
			mu.Unlock()
		}()
	}
	wg.Wait()
	return records, time.Since(start), nil
}

// replyBytes is the W1/W2 reply size; tests build options directly, so 0 means the default.
func replyBytes(opts options) int {
	if opts.bytes > 0 {
		return opts.bytes
	}
	return w12Bytes
}

func runReq(target string, dialTimeout, ioTimeout time.Duration, delayMs, expectedBytes int) record {
	t0 := time.Now()
	rec := record{
		startUTC: t0.UTC().Format("2006-01-02T15:04:05.000Z"),
		outcome:  "error",
	}

	conn, err := net.DialTimeout("tcp4", target, dialTimeout)
	rec.connectMs = msSince(t0)
	if err != nil {
		rec.latencyMs = rec.connectMs
		rec.errMsg = err.Error()
		return rec
	}
	defer conn.Close()

	tcpConn := conn.(*net.TCPConn)
	_ = tcpConn.SetDeadline(time.Now().Add(ioTimeout))

	cmd := fmt.Sprintf("REQ %d %d\n", delayMs, expectedBytes)
	nw, err := tcpConn.Write([]byte(cmd))
	rec.bytesSent = int64(nw)
	if err != nil {
		rec.latencyMs = msSince(t0)
		rec.errMsg = err.Error()
		return rec
	}
	// Signal half-close after the single request line so the relay's upstream side finishes cleanly.
	_ = tcpConn.CloseWrite()

	r := bufio.NewReader(tcpConn)
	b0, err := r.ReadByte()
	if err != nil {
		rec.latencyMs = msSince(t0)
		if errors.Is(err, io.EOF) {
			rec.errMsg = "eof before header"
		} else {
			rec.errMsg = err.Error()
		}
		return rec
	}
	rec.ttfbMs = msSince(t0)
	_ = r.UnreadByte()
	_ = b0

	header, err := r.ReadString('\n')
	rec.bytesRecv += int64(len(header))
	if err != nil {
		rec.latencyMs = msSince(t0)
		rec.errMsg = fmt.Sprintf("read header: %v", err)
		return rec
	}
	rec.backendID = strings.TrimSpace(header)
	if rec.backendID == "" {
		rec.latencyMs = msSince(t0)
		rec.errMsg = "empty backend id"
		return rec
	}

	nBody, err := io.Copy(io.Discard, r)
	rec.bytesRecv += nBody
	rec.latencyMs = msSince(t0)
	if err != nil {
		rec.errMsg = fmt.Sprintf("read body: %v", err)
		return rec
	}
	if nBody != int64(expectedBytes) {
		rec.errMsg = fmt.Sprintf("short body: got %d want %d", nBody, expectedBytes)
		return rec
	}

	rec.outcome = "ok"
	return rec
}

func runW3(target string, dialTimeout, ioTimeout time.Duration, payload []byte, wantHash [32]byte) record {
	t0 := time.Now()
	rec := record{
		startUTC: t0.UTC().Format("2006-01-02T15:04:05.000Z"),
		outcome:  "error",
	}

	conn, err := net.DialTimeout("tcp4", target, dialTimeout)
	rec.connectMs = msSince(t0)
	if err != nil {
		rec.latencyMs = rec.connectMs
		rec.errMsg = err.Error()
		return rec
	}
	defer conn.Close()

	tcpConn := conn.(*net.TCPConn)
	_ = tcpConn.SetDeadline(time.Now().Add(ioTimeout))

	type writeResult struct {
		sent int64
		err  error
	}
	writeDone := make(chan writeResult, 1)
	// Write concurrently with reading so 10 MB transfers never deadlock on full TCP buffers.
	go func() {
		bufs := net.Buffers{[]byte("ECHO\n"), payload}
		n, err := bufs.WriteTo(tcpConn)
		if err == nil {
			err = tcpConn.CloseWrite()
		}
		writeDone <- writeResult{sent: n, err: err}
	}()

	r := bufio.NewReader(tcpConn)
	var readErr error
	var nBody int64
	h := sha256.New()

	if _, err := r.ReadByte(); err != nil {
		readErr = fmt.Errorf("eof before header: %w", err)
	} else {
		rec.ttfbMs = msSince(t0)
		_ = r.UnreadByte()
		header, err := r.ReadString('\n')
		rec.bytesRecv += int64(len(header))
		if err != nil {
			readErr = fmt.Errorf("read header: %w", err)
		} else {
			rec.backendID = strings.TrimSpace(header)
			nBody, readErr = io.Copy(h, r)
			rec.bytesRecv += nBody
		}
	}

	wr := <-writeDone
	rec.bytesSent = wr.sent
	rec.latencyMs = msSince(t0)

	if wr.err != nil {
		rec.errMsg = fmt.Sprintf("write: %v", wr.err)
		return rec
	}
	if readErr != nil {
		rec.errMsg = readErr.Error()
		return rec
	}
	if rec.backendID == "" {
		rec.errMsg = "empty backend id"
		return rec
	}
	if nBody != int64(len(payload)) {
		rec.errMsg = fmt.Sprintf("short echo: got %d want %d", nBody, len(payload))
		return rec
	}
	if !bytes.Equal(h.Sum(nil), wantHash[:]) {
		rec.errMsg = "sha256 mismatch"
		return rec
	}

	rec.outcome = "ok"
	return rec
}

func msSince(t time.Time) float64 {
	return float64(time.Since(t).Microseconds()) / 1000.0
}

func writeCSV(path string, records []record) error {
	var w io.Writer
	if path == "-" {
		w = os.Stdout
	} else {
		if dir := filepath.Dir(path); dir != "" && dir != "." {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return err
			}
		}
		f, err := os.Create(path)
		if err != nil {
			return err
		}
		defer f.Close()
		w = f
	}

	cw := csv.NewWriter(w)
	header := []string{
		"start_time_utc", "connect_ms", "ttfb_ms", "latency_ms",
		"backend_id", "bytes_sent", "bytes_recv", "outcome", "error",
	}
	if err := cw.Write(header); err != nil {
		return err
	}
	for _, r := range records {
		row := []string{
			r.startUTC,
			fmt.Sprintf("%.3f", r.connectMs),
			fmt.Sprintf("%.3f", r.ttfbMs),
			fmt.Sprintf("%.3f", r.latencyMs),
			r.backendID,
			strconv.FormatInt(r.bytesSent, 10),
			strconv.FormatInt(r.bytesRecv, 10),
			r.outcome,
			r.errMsg,
		}
		if err := cw.Write(row); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

func summarize(opts options, records []record, elapsed time.Duration) summary {
	s := summary{
		mode:        opts.mode,
		workload:    opts.workload,
		target:      opts.target,
		concurrency: opts.concurrency,
		bytes:       opts.bytes,
		total:       len(records),
		elapsed:     elapsed,
		perBackend:  make(map[string]int),
		errCounts:   make(map[string]int),
	}

	latencies := make([]float64, 0, len(records))
	for _, r := range records {
		s.totalBytes += r.bytesSent + r.bytesRecv
		if r.outcome == "ok" {
			s.ok++
			latencies = append(latencies, r.latencyMs)
			s.perBackend[r.backendID]++
		} else {
			s.failed++
			s.errCounts[r.errMsg]++
		}
	}

	if len(latencies) > 0 {
		sort.Float64s(latencies)
		s.hasLatency = true
		s.p50Ms = percentile(latencies, 0.50)
		s.p95Ms = percentile(latencies, 0.95)
		s.p99Ms = percentile(latencies, 0.99)
	}
	return s
}

func percentile(sorted []float64, q float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(math.Ceil(q*float64(len(sorted)))) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}

func printSummary(w io.Writer, s summary) {
	rate := 0.0
	if s.total > 0 {
		rate = 100.0 * float64(s.ok) / float64(s.total)
	}
	secs := s.elapsed.Seconds()
	if secs <= 0 {
		secs = 1e-9
	}
	rps := float64(s.ok) / secs
	mbps := float64(s.totalBytes) / (1024 * 1024) / secs

	fmt.Fprintf(w, "Mode=%s Workload=%s Target=%s Concurrency=%d Bytes=%d\n", s.mode, s.workload, s.target, s.concurrency, s.bytes)
	fmt.Fprintf(w, "Requests: total=%d ok=%d failed=%d success_rate=%.2f%% elapsed=%.3fs\n",
		s.total, s.ok, s.failed, rate, secs)
	fmt.Fprintf(w, "Throughput: %.2f req/s (%.2f MiB/s)\n", rps, mbps)
	if s.hasLatency {
		fmt.Fprintf(w, "Latency (ms): p50=%.3f p95=%.3f p99=%.3f\n", s.p50Ms, s.p95Ms, s.p99Ms)
	} else {
		fmt.Fprintln(w, "Latency (ms): p50=n/a p95=n/a p99=n/a")
	}

	backends := make([]string, 0, len(s.perBackend))
	for k := range s.perBackend {
		backends = append(backends, k)
	}
	sort.Strings(backends)
	fmt.Fprint(w, "Per-backend counts:")
	if len(backends) == 0 {
		fmt.Fprintln(w, " none")
	} else {
		for _, k := range backends {
			fmt.Fprintf(w, " %s=%d", k, s.perBackend[k])
		}
		fmt.Fprintln(w)
	}

	if len(s.errCounts) > 0 {
		errs := make([]string, 0, len(s.errCounts))
		for k := range s.errCounts {
			errs = append(errs, k)
		}
		sort.Strings(errs)
		fmt.Fprintln(w, "Errors:")
		for _, k := range errs {
			fmt.Fprintf(w, "  %dx %s\n", s.errCounts[k], k)
		}
	}
}
