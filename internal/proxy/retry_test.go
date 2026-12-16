package proxy

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/Muhammad-Hamza-dev-1899/3rd_Semester_CN_Project_TCP_Load_Balancer_and_Health_Checker/internal/backend"
)

// closedAddr reserves a TCP port and immediately closes it so dialing returns ECONNREFUSED.
func closedAddr(t *testing.T) string {
	t.Helper()
	ln := listen(t)
	addr := ln.Addr().String()
	ln.Close()
	return addr
}

// TestRetryDeadBackendMarkedHealthy verifies that if a backend dies while still
// marked UP, the LB releases it and fails over to a healthy reachable backend
// under both round_robin and least_conn, returning all active counts to 0.
func TestRetryDeadBackendMarkedHealthy(t *testing.T) {
	for _, lc := range []bool{false, true} {
		t.Run(fmt.Sprintf("leastConn=%v", lc), func(t *testing.T) {
			dead := closedAddr(t)
			liveLn := listen(t)
			go backend.Serve(liveLn, "live-backend")

			p := upPool(lc, dead, liveLn.Addr().String())
			lln := listen(t)
			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)
			go Serve(ctx, lln, p, Options{ConnectTimeout: time.Second, MaxRetries: 1})

			var wg sync.WaitGroup
			errs := make(chan error, 20)
			for i := 0; i < 20; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					id, err := request(lln.Addr().String(), 10)
					if err != nil {
						errs <- err
						return
					}
					if id != "live-backend" {
						errs <- fmt.Errorf("got id %q, want live-backend", id)
					}
				}()
			}
			wg.Wait()
			close(errs)
			for err := range errs {
				t.Fatal(err)
			}

			waitIdle(t, p)
			if p.Backends()[0].Total() != 0 {
				t.Fatalf("dead backend Total=%d, want 0", p.Backends()[0].Total())
			}
			if p.Backends()[1].Total() != 20 {
				t.Fatalf("live backend Total=%d, want 20", p.Backends()[1].Total())
			}
		})
	}
}

// TestRetryLimitRespected verifies that at most max_retries extra attempts occur.
func TestRetryLimitRespected(t *testing.T) {
	// 3 dead backends followed by 1 live backend, all marked UP, in round_robin order.
	liveLn := listen(t)
	go backend.Serve(liveLn, "b4")
	addrs := []string{closedAddr(t), closedAddr(t), closedAddr(t), liveLn.Addr().String()}

	// maxRetries = 2 allows 3 total attempts (b1, b2, b3): first client must NOT reach b4.
	p2 := upPool(false, addrs...)
	lln2 := listen(t)
	ctx2, cancel2 := context.WithCancel(context.Background())
	t.Cleanup(cancel2)
	go Serve(ctx2, lln2, p2, Options{ConnectTimeout: 500 * time.Millisecond, MaxRetries: 2})

	if id, err := request(lln2.Addr().String(), 0); err == nil {
		t.Fatalf("expected failure when 3 dead backends precede live one and maxRetries=2, got %q", id)
	}
	waitIdle(t, p2)

	// maxRetries = 3 allows 4 total attempts: first client reaches b4 and succeeds.
	p3 := upPool(false, addrs...)
	lln3 := listen(t)
	ctx3, cancel3 := context.WithCancel(context.Background())
	t.Cleanup(cancel3)
	go Serve(ctx3, lln3, p3, Options{ConnectTimeout: 500 * time.Millisecond, MaxRetries: 3})

	id, err := request(lln3.Addr().String(), 0)
	if err != nil {
		t.Fatalf("expected success with maxRetries=3, got %v", err)
	}
	if id != "b4" {
		t.Fatalf("got backend %q, want b4", id)
	}
	waitIdle(t, p3)
}

// TestNeverReplayAfterForwardingStarts verifies F6: once a backend accepts the TCP
// connection and receives client bytes, an error/drop does not retry another backend.
func TestNeverReplayAfterForwardingStarts(t *testing.T) {
	// Backend 1 accepts, reads some bytes, and drops immediately without replying.
	dropLn := listen(t)
	var dropHits atomic.Int32
	go func() {
		for {
			c, err := dropLn.Accept()
			if err != nil {
				return
			}
			dropHits.Add(1)
			go func(conn net.Conn) {
				buf := make([]byte, 32)
				conn.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
				_, _ = conn.Read(buf)
				conn.Close()
			}(c)
		}
	}()

	liveLn := listen(t)
	var liveHits atomic.Int32
	go func() {
		for {
			c, err := liveLn.Accept()
			if err != nil {
				return
			}
			liveHits.Add(1)
			c.Close()
		}
	}()

	p := upPool(false, dropLn.Addr().String(), liveLn.Addr().String())
	lln := listen(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go Serve(ctx, lln, p, Options{ConnectTimeout: time.Second, MaxRetries: 2})

	if id, err := request(lln.Addr().String(), 0); err == nil {
		t.Fatalf("expected error after backend closed mid-request, got %q", id)
	}
	if dropHits.Load() != 1 || liveHits.Load() != 0 {
		t.Fatalf("expected dropHits=1 liveHits=0 (no replay), got %d/%d", dropHits.Load(), liveHits.Load())
	}
	waitIdle(t, p)
}

// TestDownDoesNotKillActiveConnection verifies F8: marking a backend DOWN while
// a client connection is active lets that connection finish normally.
func TestDownDoesNotKillActiveConnection(t *testing.T) {
	b1Ln := listen(t)
	go backend.Serve(b1Ln, "b1")
	b2Ln := listen(t)
	go backend.Serve(b2Ln, "b2")

	p := upPool(false, b1Ln.Addr().String(), b2Ln.Addr().String())
	lln := listen(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go Serve(ctx, lln, p, Options{ConnectTimeout: time.Second, MaxRetries: 2})

	// Start a slower request on b1 (first in RR order).
	c, err := net.Dial("tcp4", lln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := fmt.Fprint(c, "REQ 250 1024\n"); err != nil {
		t.Fatal(err)
	}

	// Wait briefly so the relay is active on b1, then mark b1 DOWN.
	time.Sleep(50 * time.Millisecond)
	p.Backends()[0].SetHealthy(false)

	// New requests must skip b1 and land on b2.
	newID, err := request(lln.Addr().String(), 0)
	if err != nil || newID != "b2" {
		t.Fatalf("new request got id=%q err=%v, want b2", newID, err)
	}

	// The original in-flight request on b1 must still finish cleanly with all 1024 bytes.
	r := bufio.NewReader(c)
	id, err := r.ReadString('\n')
	if err != nil || id != "b1\n" {
		t.Fatalf("in-flight id=%q err=%v", id, err)
	}
	body, err := io.ReadAll(r)
	c.Close()
	if err != nil || len(body) != 1024 {
		t.Fatalf("in-flight body len=%d err=%v", len(body), err)
	}
	waitIdle(t, p)
}

type flakyListener struct {
	net.Listener
	injected atomic.Bool
}

func (f *flakyListener) Accept() (net.Conn, error) {
	if !f.injected.Swap(true) {
		return nil, syscall.EMFILE
	}
	return f.Listener.Accept()
}

// TestAcceptLoopSurvivesTempError verifies that temporary Accept errors (e.g. EMFILE)
// trigger a brief backoff and keep serving instead of crashing the LB.
func TestAcceptLoopSurvivesTempError(t *testing.T) {
	bln := listen(t)
	go backend.Serve(bln, "b1")

	rawLn, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	fln := &flakyListener{Listener: rawLn}

	p := upPool(false, bln.Addr().String())
	serveErr := make(chan error, 1)
	go func() {
		serveErr <- Serve(context.Background(), fln, p, Options{ConnectTimeout: time.Second})
	}()

	// First Accept returns syscall.EMFILE; Serve must back off and accept our request.
	id, err := request(rawLn.Addr().String(), 0)
	if err != nil || id != "b1" {
		t.Fatalf("expected request to succeed after EMFILE recovery, got id=%q err=%v", id, err)
	}

	rawLn.Close()
	if err := <-serveErr; !errors.Is(err, net.ErrClosed) {
		t.Fatalf("Serve returned %v, want net.ErrClosed", err)
	}
}
