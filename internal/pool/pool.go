// Package pool holds the backends and picks one per client connection.
package pool

import (
	"sync"
	"sync/atomic"
)

// Backend is one upstream server plus its live counters.
//
// Counters use sync/atomic: many connection goroutines update them at the
// same time, and an atomic add is a single CPU instruction that can never
// be "half done", so no lock is needed for a simple counter.
type Backend struct {
	Addr string

	healthy  atomic.Bool  // set by the health checker (M4)
	active   atomic.Int64 // connections open right now (Least-Conn uses this)
	total    atomic.Int64 // connections served since start
	bytesIn  atomic.Int64 // client -> backend
	bytesOut atomic.Int64 // backend -> client
}

func (b *Backend) Healthy() bool          { return b.healthy.Load() }
func (b *Backend) SetHealthy(up bool)     { b.healthy.Store(up) }
func (b *Backend) Active() int64          { return b.active.Load() }
func (b *Backend) Total() int64           { return b.total.Load() }
func (b *Backend) Bytes() (in, out int64) { return b.bytesIn.Load(), b.bytesOut.Load() }

// AddTraffic records one finished connection's byte counts.
func (b *Backend) AddTraffic(in, out int64) {
	b.bytesIn.Add(in)
	b.bytesOut.Add(out)
}

// MarkServed counts one connection that reached the backend.
func (b *Backend) MarkServed() { b.total.Add(1) }

// Pool picks backends using round_robin or least_conn.
type Pool struct {
	backends  []*Backend
	leastConn bool

	// mu makes "choose a backend + increment its active count" one
	// indivisible step. Without it, two goroutines running Least-Conn at
	// the same moment could both see backend-2 at 0 and both pick it.
	// Atomics protect one number; a mutex protects a multi-step decision.
	mu   sync.Mutex
	next int // rotating start index (only touched while holding mu)
}

// New creates a pool. Backends start DOWN (spec F5): the health checker
// must see `rise` good probes before any traffic is sent to them.
func New(addrs []string, leastConn bool) *Pool {
	p := &Pool{leastConn: leastConn}
	for _, a := range addrs {
		p.backends = append(p.backends, &Backend{Addr: a})
	}
	return p
}

// Backends returns all backends (for the health checker and /status).
func (p *Pool) Backends() []*Backend { return p.backends }

// Acquire picks a healthy backend and increments its active count.
// It returns nil if every backend is DOWN (caller must fail closed).
// Every non-nil result must be paired with exactly one Release.
func (p *Pool) Acquire() *Backend {
	p.mu.Lock()
	defer p.mu.Unlock()

	var b *Backend
	if p.leastConn {
		b = p.pickLeastConn()
	} else {
		b = p.pickRoundRobin()
	}
	if b != nil {
		b.active.Add(1)
	}
	return b
}

// Release undoes Acquire. Call it with defer so it runs exactly once.
func (p *Pool) Release(b *Backend) { b.active.Add(-1) }

// pickRoundRobin walks forward from p.next and takes the first healthy
// backend. DOWN backends are skipped, so traffic cycles over UP ones only.
func (p *Pool) pickRoundRobin() *Backend {
	n := len(p.backends)
	for i := 0; i < n; i++ {
		idx := (p.next + i) % n
		if b := p.backends[idx]; b.Healthy() {
			p.next = (idx + 1) % n // next call starts after this one
			return b
		}
	}
	return nil
}

// pickLeastConn takes the healthy backend with the fewest active
// connections. Ties go to the first one found starting from p.next, and
// p.next moves forward every call, so tied backends take turns.
func (p *Pool) pickLeastConn() *Backend {
	n := len(p.backends)
	var best *Backend
	for i := 0; i < n; i++ {
		b := p.backends[(p.next+i)%n]
		if !b.Healthy() {
			continue
		}
		if best == nil || b.Active() < best.Active() {
			best = b
		}
	}
	p.next = (p.next + 1) % n
	return best
}
