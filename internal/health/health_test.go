package health

import (
	"context"
	"fmt"
	"net"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Muhammad-Hamza-dev-1899/3rd_Semester_CN_Project_TCP_Load_Balancer_and_Health_Checker/internal/backend"
	"github.com/Muhammad-Hamza-dev-1899/3rd_Semester_CN_Project_TCP_Load_Balancer_and_Health_Checker/internal/config"
	"github.com/Muhammad-Hamza-dev-1899/3rd_Semester_CN_Project_TCP_Load_Balancer_and_Health_Checker/internal/pool"
)

func listen(t *testing.T) net.Listener {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	return ln
}

// waitHealthy polls until b.Healthy() equals want or fails after timeout.
func waitHealthy(t *testing.T, b *pool.Backend, want bool, timeout time.Duration) time.Duration {
	t.Helper()
	start := time.Now()
	deadline := start.Add(timeout)
	for time.Now().Before(deadline) {
		if b.Healthy() == want {
			return time.Since(start)
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("%s healthy=%v after %v, want %v", b.Addr, b.Healthy(), timeout, want)
	return 0
}

// TestRiseFallAndStreakReset verifies that backends start DOWN, require rise
// consecutive successes to go UP, fall consecutive failures to go DOWN, and
// reset streaks on any opposite outcome.
func TestRiseFallAndStreakReset(t *testing.T) {
	// Scripted fake backend: each probe pops the next response.
	// Outcomes: true = reply "PONG ok\n", false = close immediately without PONG.
	var mu sync.Mutex
	// rise=2, fall=3:
	// 1: ok (streak 1 -> still DOWN)
	// 2: fail (resets rise streak -> still DOWN)
	// 3: ok (streak 1 -> still DOWN)
	// 4: ok (streak 2 -> UP!)
	// 5: fail (fail streak 1 -> still UP)
	// 6: fail (fail streak 2 -> still UP)
	// 7: ok (resets fall streak -> still UP)
	// 8: fail (fail streak 1 -> still UP)
	// 9: fail (fail streak 2 -> still UP)
	// 10: fail (fail streak 3 -> DOWN!)
	script := []bool{true, false, true, true, false, false, true, false, false, false}
	var idx int

	ln := listen(t)
	doneAccept := make(chan struct{})
	go func() {
		defer close(doneAccept)
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			var ok bool
			if idx < len(script) {
				ok = script[idx]
				idx++
			}
			mu.Unlock()
			if ok {
				c.Write([]byte("PONG ok\n"))
			}
			c.Close()
		}
	}()

	p := pool.New([]string{ln.Addr().String()}, false)
	b := p.Backends()[0]
	if b.Healthy() {
		t.Fatal("backend should start DOWN")
	}

	var logs []string
	var logMu sync.Mutex
	checker := New(p, config.Health{
		Inter:     30 * time.Millisecond,
		Timeout:   20 * time.Millisecond,
		Fall:      3,
		Rise:      2,
		ProbeMode: config.ProbeApp,
	})
	checker.logf = func(format string, args ...any) {
		logMu.Lock()
		defer logMu.Unlock()
		logs = append(logs, fmt.Sprintf(format, args...))
	}

	// Track every state change observed via polling? Better: capture timestamps from logs
	// and verify exact transitions count and streak resets.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		checker.Run(ctx)
		close(done)
	}()

	// Wait until all 10 scripted probes have run and backend has transitioned DOWN.
	waitHealthy(t, b, true, 500*time.Millisecond)
	upAt := b.LastChange()
	waitHealthy(t, b, false, 1*time.Second)
	downAt := b.LastChange()
	if !downAt.After(upAt) {
		t.Fatalf("expected downAt (%v) > upAt (%v)", downAt, upAt)
	}

	cancel()
	<-done

	mu.Lock()
	ran := idx
	mu.Unlock()
	if ran < len(script) {
		t.Fatalf("expected all %d scripted probes to run before DOWN, only %d ran", len(script), ran)
	}

	logMu.Lock()
	defer logMu.Unlock()
	if len(logs) != 2 {
		t.Fatalf("expected 2 state transitions (DOWN->UP->DOWN), got %d: %v", len(logs), logs)
	}
	if !strings.Contains(logs[0], "state=UP") || !strings.Contains(logs[1], "state=DOWN") {
		t.Fatalf("unexpected transition logs: %v", logs)
	}
	if !strings.Contains(logs[0], "Z ") || !strings.Contains(logs[1], "Z ") {
		t.Fatalf("expected UTC millisecond timestamp ending in Z, got: %v", logs)
	}
}

// TestAcceptWithoutReply tests a server that completes TCP handshakes (like a
// paused container) but never writes PONG: app mode marks it DOWN, tcp_connect marks it UP.
func TestAcceptWithoutReply(t *testing.T) {
	ln := listen(t)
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
			c, err := ln.Accept()
			if err != nil {
				return
			}
			// Hold socket open and stay completely silent.
			mu.Lock()
			conns = append(conns, c)
			mu.Unlock()
		}
	}()

	// 1) app mode: probes time out waiting for PONG, so backend remains DOWN.
	pApp := pool.New([]string{ln.Addr().String()}, false)
	ctxApp, cancelApp := context.WithCancel(context.Background())
	doneApp := make(chan struct{})
	go func() {
		New(pApp, config.Health{
			Inter:     40 * time.Millisecond,
			Timeout:   25 * time.Millisecond,
			Fall:      3,
			Rise:      2,
			ProbeMode: config.ProbeApp,
		}).Run(ctxApp)
		close(doneApp)
	}()
	time.Sleep(180 * time.Millisecond)
	if pApp.Backends()[0].Healthy() {
		cancelApp()
		<-doneApp
		t.Fatal("app mode marked silent listener UP")
	}
	cancelApp()
	<-doneApp

	// 2) tcp_connect mode: TCP handshake alone succeeds, so backend goes UP.
	pTCP := pool.New([]string{ln.Addr().String()}, false)
	ctxTCP, cancelTCP := context.WithCancel(context.Background())
	defer cancelTCP()
	doneTCP := make(chan struct{})
	go func() {
		New(pTCP, config.Health{
			Inter:     40 * time.Millisecond,
			Timeout:   25 * time.Millisecond,
			Fall:      3,
			Rise:      2,
			ProbeMode: config.ProbeTCPConnect,
		}).Run(ctxTCP)
		close(doneTCP)
	}()
	waitHealthy(t, pTCP.Backends()[0], true, 500*time.Millisecond)
	cancelTCP()
	<-doneTCP
}

// TestDetectionWithinDefaultBudget checks that with default settings
// (inter=500ms, timeout=300ms, fall=3, rise=2), a frozen backend is marked DOWN
// in roughly <= 1.8s (and definitely well under the 2.4s drifted bound).
func TestDetectionWithinDefaultBudget(t *testing.T) {
	ln := listen(t)
	var freeze atomic.Bool
	var held []net.Conn
	var mu sync.Mutex
	t.Cleanup(func() {
		mu.Lock()
		for _, c := range held {
			c.Close()
		}
		mu.Unlock()
	})

	// Run real PING/PONG until freeze=true, then accept and hold silent to trigger timeouts.
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			if freeze.Load() {
				mu.Lock()
				held = append(held, c)
				mu.Unlock()
				continue
			}
			go func(conn net.Conn) {
				defer conn.Close()
				buf := make([]byte, 16)
				n, err := conn.Read(buf)
				if err == nil && strings.HasPrefix(string(buf[:n]), "PING") {
					conn.Write([]byte("PONG b1\n"))
				}
			}(c)
		}
	}()

	p := pool.New([]string{ln.Addr().String()}, false)
	b := p.Backends()[0]

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		New(p, config.Health{
			Inter:     500 * time.Millisecond,
			Timeout:   300 * time.Millisecond,
			Fall:      3,
			Rise:      2,
			ProbeMode: config.ProbeApp,
		}).Run(ctx)
		close(done)
	}()

	// Initial probe at t=0, second at t=500ms -> UP around 500ms.
	waitHealthy(t, b, true, 1200*time.Millisecond)

	// Freeze the backend right after it became UP.
	freeze.Store(true)
	detectedIn := waitHealthy(t, b, false, 2000*time.Millisecond)
	t.Logf("default settings freeze detection time: %v", detectedIn)
	// Worst-case ticker schedule: 3 ticks (500ms) + final timeout (300ms) = 1.8s.
	if detectedIn > 1950*time.Millisecond {
		t.Fatalf("detection took %v, expected <= ~1.8s", detectedIn)
	}

	cancel()
	<-done
}

// TestPingAgainstRealBackend verifies app probes succeed against internal/backend.
func TestPingAgainstRealBackend(t *testing.T) {
	ln := listen(t)
	go backend.Serve(ln, "backend-real")

	before := runtime.NumGoroutine()
	p := pool.New([]string{ln.Addr().String()}, false)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		New(p, config.Health{
			Inter:     30 * time.Millisecond,
			Timeout:   20 * time.Millisecond,
			Fall:      3,
			Rise:      2,
			ProbeMode: config.ProbeApp,
		}).Run(ctx)
		close(done)
	}()

	waitHealthy(t, p.Backends()[0], true, 500*time.Millisecond)
	cancel()
	<-done
	// Give runtime a moment to retire goroutines.
	deadline := time.Now().Add(500 * time.Millisecond)
	for runtime.NumGoroutine() > before+1 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
}
