package proxy

import (
	"bytes"
	"context"
	"io"
	"net"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/Muhammad-Hamza-dev-1899/3rd_Semester_CN_Project_TCP_Load_Balancer_and_Health_Checker/internal/backend"
)

// TestIdleConnectionClosed checks that a connection silent in both directions
// is closed after idle_timeout and releases its backend active count.
func TestIdleConnectionClosed(t *testing.T) {
	// Dummy backend that accepts and sits silently forever.
	bln := listen(t)
	accepted := make(chan net.Conn, 1)
	go func() {
		for {
			c, err := bln.Accept()
			if err != nil {
				return
			}
			accepted <- c
		}
	}()

	p := upPool(false, bln.Addr().String())
	lln := listen(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go Serve(ctx, lln, p, Options{
		ConnectTimeout: time.Second,
		IdleTimeout:    120 * time.Millisecond,
	})

	c, err := net.Dial("tcp4", lln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	bconn := <-accepted
	defer bconn.Close()

	start := time.Now()
	buf := make([]byte, 16)
	c.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, err = c.Read(buf)
	if err == nil {
		t.Fatal("expected idle connection to be closed")
	}
	elapsed := time.Since(start)
	if elapsed < 100*time.Millisecond || elapsed > 800*time.Millisecond {
		t.Fatalf("closed in %v, want ~120ms", elapsed)
	}

	waitIdle(t, p)
}

// TestOneWayStreamSurvivesIdleTimeout checks that a continuous one-way transfer
// longer than idle_timeout is NOT cut off while the reverse direction is silent.
func TestOneWayStreamSurvivesIdleTimeout(t *testing.T) {
	// Custom sink backend: receives one-way client chunks for >2x idle_timeout
	// without writing anything back until client closes write.
	bln := listen(t)
	go func() {
		for {
			c, err := bln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				n, err := io.Copy(io.Discard, conn)
				if err == nil && n > 0 {
					conn.Write([]byte("DONE"))
				}
			}(c)
		}
	}()

	p := upPool(false, bln.Addr().String())
	lln := listen(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	idle := 100 * time.Millisecond
	go Serve(ctx, lln, p, Options{
		ConnectTimeout: time.Second,
		IdleTimeout:    idle,
	})

	c, err := net.Dial("tcp4", lln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	tcpConn := c.(*net.TCPConn)
	tcpConn.SetDeadline(time.Now().Add(3 * time.Second))

	// Send 250ms of chunks every 25ms (> 2.5x idle_timeout) with zero bytes coming back.
	chunk := bytes.Repeat([]byte("a"), 512)
	for i := 0; i < 10; i++ {
		if _, err := tcpConn.Write(chunk); err != nil {
			t.Fatalf("write %d failed early: %v", i, err)
		}
		time.Sleep(25 * time.Millisecond)
	}
	if err := tcpConn.CloseWrite(); err != nil {
		t.Fatal(err)
	}

	reply, err := io.ReadAll(tcpConn)
	if err != nil {
		t.Fatal(err)
	}
	if string(reply) != "DONE" {
		t.Fatalf("got %q, want DONE", reply)
	}
	waitIdle(t, p)
}

// TestBlockedWriteTimesOut checks that if a backend stops reading so the LB's
// Write blocks once kernel buffers fill, idle_timeout still fires and unblocks it.
func TestBlockedWriteTimesOut(t *testing.T) {
	bln := listen(t)
	var conns []net.Conn
	var mu sync.Mutex
	t.Cleanup(func() {
		mu.Lock()
		for _, c := range conns {
			c.Close()
		}
		mu.Unlock()
	})
	go func() {
		for {
			c, err := bln.Accept()
			if err != nil {
				return
			}
			// Never call Read on c so the socket recv buffer fills up.
			mu.Lock()
			conns = append(conns, c)
			mu.Unlock()
		}
	}()

	p := upPool(false, bln.Addr().String())
	lln := listen(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go Serve(ctx, lln, p, Options{
		ConnectTimeout: time.Second,
		IdleTimeout:    150 * time.Millisecond,
	})

	c, err := net.Dial("tcp4", lln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	// Blast data until the LB's write to the unread backend blocks and idle_timeout kills it.
	c.SetDeadline(time.Now().Add(4 * time.Second))
	buf := make([]byte, 64*1024)
	for {
		if _, err := c.Write(buf); err != nil {
			break
		}
	}
	waitIdle(t, p)
}

// TestLiveByteCountersDuringTransfer verifies bytes in/out update while a relay is still open.
func TestLiveByteCountersDuringTransfer(t *testing.T) {
	bln := listen(t)
	go backend.Serve(bln, "b1")

	p := upPool(false, bln.Addr().String())
	b := p.Backends()[0]
	lln := listen(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go Serve(ctx, lln, p, Options{
		ConnectTimeout: time.Second,
		IdleTimeout:    2 * time.Second,
	})

	c, err := net.Dial("tcp4", lln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(3 * time.Second))

	payload := bytes.Repeat([]byte("x"), 2048)
	if _, err := c.Write(append([]byte("ECHO\n"), payload...)); err != nil {
		t.Fatal(err)
	}

	// Read the header + echoed payload WITHOUT closing client yet: relay is still open!
	got := make([]byte, len("b1\n")+len(payload))
	if _, err := io.ReadFull(c, got); err != nil {
		t.Fatal(err)
	}

	// Wait briefly for the LB goroutine to execute AddBytesOut right after Write returns,
	// while the connection is still open (Active() == 1).
	deadline := time.Now().Add(500 * time.Millisecond)
	wantIn, wantOut := int64(len("ECHO\n")+len(payload)), int64(len(got))
	for time.Now().Before(deadline) {
		in, out := b.Bytes()
		if in >= wantIn && out >= wantOut {
			if b.Active() != 1 {
				t.Fatalf("expected connection still active while verifying live counters, got %d", b.Active())
			}
			c.Close()
			waitIdle(t, p)
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	in, out := b.Bytes()
	t.Fatalf("expected live byte counts while connection open, got in=%d out=%d", in, out)
}

// TestGoroutineCountReturnsToBaseline checks that active relays, idle timeouts,
// and context shutdown leave zero leaked goroutines.
func TestGoroutineCountReturnsToBaseline(t *testing.T) {
	// Warm up runtime/test goroutines before recording baseline.
	runtime.GC()
	baseline := runtime.NumGoroutine()

	bln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go backend.Serve(bln, "b1")

	p := upPool(false, bln.Addr().String())
	lln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	serveDone := make(chan error, 1)
	go func() {
		serveDone <- Serve(ctx, lln, p, Options{
			ConnectTimeout: time.Second,
			IdleTimeout:    80 * time.Millisecond,
		})
	}()

	// Mix normal concurrent requests and idle connections that hit idle_timeout.
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			if idx%4 == 0 {
				c, err := net.Dial("tcp4", lln.Addr().String())
				if err != nil {
					return
				}
				buf := make([]byte, 8)
				c.Read(buf) // blocks until idle_timeout closes it
				c.Close()
				return
			}
			_, _ = request(lln.Addr().String(), 10)
		}(i)
	}
	wg.Wait()
	waitIdle(t, p)

	cancel()
	if err := <-serveDone; err != nil {
		t.Fatalf("Serve returned %v on clean shutdown, want nil", err)
	}
	bln.Close()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if runtime.NumGoroutine() <= baseline {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("goroutine leak: got %d, baseline %d", runtime.NumGoroutine(), baseline)
}
