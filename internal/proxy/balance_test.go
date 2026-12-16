package proxy

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Muhammad-Hamza-dev-1899/3rd_Semester_CN_Project_TCP_Load_Balancer_and_Health_Checker/internal/backend"
	"github.com/Muhammad-Hamza-dev-1899/3rd_Semester_CN_Project_TCP_Load_Balancer_and_Health_Checker/internal/pool"
)

// upPool builds a pool with every backend marked UP (no health checker yet).
func upPool(leastConn bool, addrs ...string) *pool.Pool {
	p := pool.New(addrs, leastConn)
	for _, b := range p.Backends() {
		b.SetHealthy(true)
	}
	return p
}

// startCluster starts 4 in-process backends and an LB in front of them.
func startCluster(t *testing.T, leastConn bool) (lbAddr string, p *pool.Pool) {
	t.Helper()
	var addrs []string
	for i := 1; i <= 4; i++ {
		ln := listen(t)
		go backend.Serve(ln, fmt.Sprintf("backend-%d", i))
		addrs = append(addrs, ln.Addr().String())
	}
	p = upPool(leastConn, addrs...)
	lln := listen(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go Serve(ctx, lln, p, Options{ConnectTimeout: time.Second, MaxRetries: 2})
	return lln.Addr().String(), p
}

// request sends "REQ <delay> 16" through the LB and returns the backend ID.
func request(lbAddr string, delayMs int) (string, error) {
	c, err := net.Dial("tcp4", lbAddr)
	if err != nil {
		return "", err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(10 * time.Second))
	fmt.Fprintf(c, "REQ %d 16\n", delayMs)
	r := bufio.NewReader(c)
	id, err := r.ReadString('\n')
	if err != nil {
		return "", err
	}
	if _, err := io.Copy(io.Discard, r); err != nil { // drain body until EOF
		return "", err
	}
	return strings.TrimSpace(id), nil
}

// waitIdle waits until every backend's active count is back to 0.
// (The LB's Release runs a moment after the client sees EOF.)
func waitIdle(t *testing.T, p *pool.Pool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		busy := false
		for _, b := range p.Backends() {
			if b.Active() != 0 {
				busy = true
			}
		}
		if !busy {
			return
		}
		if time.Now().After(deadline) {
			for _, b := range p.Backends() {
				t.Errorf("%s active=%d, want 0", b.Addr, b.Active())
			}
			t.FailNow()
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// F3 end-to-end: 400 sequential connections -> 100 ± 1 per backend.
func TestRoundRobinThroughLB(t *testing.T) {
	lbAddr, p := startCluster(t, false)
	count := map[string]int{}
	for i := 0; i < 400; i++ {
		id, err := request(lbAddr, 0)
		if err != nil {
			t.Fatal(err)
		}
		count[id]++
	}
	for i := 1; i <= 4; i++ {
		if n := count[fmt.Sprintf("backend-%d", i)]; n < 99 || n > 101 {
			t.Fatalf("uneven split: %v", count)
		}
	}
	t.Logf("split: %v", count)
	waitIdle(t, p)
}

// F2 + F4: 100 clients at the same time, each held open ~200 ms so they
// really overlap. All must succeed, and counts must return to 0.
func TestHundredConcurrent(t *testing.T) {
	for _, lc := range []bool{false, true} {
		t.Run(fmt.Sprintf("leastConn=%v", lc), func(t *testing.T) {
			lbAddr, p := startCluster(t, lc)
			var wg sync.WaitGroup
			errs := make(chan error, 100)
			for i := 0; i < 100; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					if _, err := request(lbAddr, 200); err != nil {
						errs <- err
					}
				}()
			}
			wg.Wait()
			close(errs)
			for err := range errs {
				t.Error(err)
			}
			waitIdle(t, p)
			var total int64
			for _, b := range p.Backends() {
				total += b.Total()
			}
			if total != 100 {
				t.Fatalf("total served = %d, want 100", total)
			}
		})
	}
}

// Fail closed: with every backend DOWN the LB must close the client at once.
func TestAllDownFailsClosed(t *testing.T) {
	lbAddr, p := startCluster(t, false)
	for _, b := range p.Backends() {
		b.SetHealthy(false)
	}
	start := time.Now()
	if _, err := request(lbAddr, 0); err == nil {
		t.Fatal("expected the connection to be closed with no reply")
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("took %v to close; should be immediate", d)
	}
}
