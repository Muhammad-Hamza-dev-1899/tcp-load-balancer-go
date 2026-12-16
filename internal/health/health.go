// Package health actively probes backends on a fixed period and updates their health state.
package health

import (
	"bufio"
	"context"
	"fmt"
	"log"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/Muhammad-Hamza-dev-1899/3rd_Semester_CN_Project_TCP_Load_Balancer_and_Health_Checker/internal/config"
	"github.com/Muhammad-Hamza-dev-1899/3rd_Semester_CN_Project_TCP_Load_Balancer_and_Health_Checker/internal/pool"
)

// Checker runs one probing goroutine per backend until its context is canceled.
type Checker struct {
	pool *pool.Pool
	cfg  config.Health
	logf func(string, ...any)
}

// New builds a Checker for p using the validated health settings in cfg.
func New(p *pool.Pool, cfg config.Health) *Checker {
	return &Checker{
		pool: p,
		cfg:  cfg,
		logf: log.Printf,
	}
}

// Run starts one probe goroutine per backend and blocks until ctx is canceled
// and all probe goroutines have exited.
func (c *Checker) Run(ctx context.Context) {
	var wg sync.WaitGroup
	for _, b := range c.pool.Backends() {
		wg.Add(1)
		go func(b *pool.Backend) {
			defer wg.Done()
			c.runBackend(ctx, b)
		}(b)
	}
	wg.Wait()
}

func (c *Checker) runBackend(ctx context.Context, b *pool.Backend) {
	// Only this goroutine reads/writes up and streak for b, so no lock is needed.
	up := false
	streak := 0

	step := func() {
		err := c.probe(ctx, b.Addr)
		if ctx.Err() != nil {
			return
		}
		if err == nil {
			if up {
				// Any success breaks a pending failure streak.
				streak = 0
				return
			}
			streak++
			if streak >= c.cfg.Rise {
				up = true
				streak = 0
				b.SetHealthy(true)
				c.logTransition(b.Addr, true, c.cfg.Rise, "probes succeeded")
			}
			return
		}

		if !up {
			// Any failure breaks a pending recovery streak.
			streak = 0
			return
		}
		streak++
		if streak >= c.cfg.Fall {
			up = false
			streak = 0
			b.SetHealthy(false)
			c.logTransition(b.Addr, false, c.cfg.Fall, err.Error())
		}
	}

	// Probe once immediately so backends can come UP without waiting a full period.
	step()

	// Use time.Ticker instead of time.Sleep so a slow/timed-out probe does not
	// drift subsequent probe start times (keeps detection bounded by ~fall*inter).
	ticker := time.NewTicker(c.cfg.Inter)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			step()
		}
	}
}

// probe executes one health check against addr within a single timeout deadline.
func (c *Checker) probe(ctx context.Context, addr string) error {
	deadline := time.Now().Add(c.cfg.Timeout)
	probeCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()

	var d net.Dialer
	conn, err := d.DialContext(probeCtx, "tcp4", addr)
	if err != nil {
		return err
	}
	defer conn.Close()

	// tcp_connect only checks whether the TCP three-way handshake succeeds.
	if c.cfg.ProbeMode == config.ProbeTCPConnect {
		return nil
	}

	// Unblock ReadString right away if the LB is shutting down mid-probe.
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()

	// One deadline covers connect + PING write + PONG read together.
	if err := conn.SetDeadline(deadline); err != nil {
		return err
	}
	if _, err := conn.Write([]byte("PING\n")); err != nil {
		return err
	}
	line, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		return err
	}
	if !strings.HasPrefix(line, "PONG ") {
		return fmt.Errorf("unexpected probe reply %q", strings.TrimSpace(line))
	}
	return nil
}

func (c *Checker) logTransition(addr string, up bool, streak int, reason string) {
	state := "DOWN"
	if up {
		state = "UP"
	}
	ts := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	c.logf("health: ts=%s backend=%s state=%s streak=%d reason=%s", ts, addr, state, streak, reason)
}
