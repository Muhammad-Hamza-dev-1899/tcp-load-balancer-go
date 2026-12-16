// Package pool holds the backends and picks one per client connection.
package pool

import (
	"sync"
	"sync/atomic"
	"time"
)

// Backend is one upstream server plus its live counters.
//
// Counters use sync/atomic: many connection goroutines update them at the
// same time, and an atomic add is a single CPU instruction that can never
// be "half done", so no lock is needed for a simple counter.
type Backend struct {
	Addr string

	healthy    atomic.Bool  // set by the health checker
	lastChange atomic.Int64 // Unix nanoseconds of last health state change
	active     atomic.Int64 // connections open right now (Least-Conn uses this)
	total      atomic.Int64 // connections served since start
	bytesIn    atomic.Int64 // client -> backend
	bytesOut   atomic.Int64 // backend -> client
}

func (b *Backend) Healthy() bool { return b.healthy.Load() }

// SetHealthy updates the backend health state and records the timestamp when it flips.
func (b *Backend) SetHealthy(up bool) {
	if b.healthy.Swap(up) != up {
		b.lastChange.Store(time.Now().UTC().UnixNano())
	}
}

// LastChange returns the UTC time of the most recent health state transition.
func (b *Backend) LastChange() time.Time {
	ns := b.lastChange.Load()
	if ns == 0 {
		return time.Time{}
	}
	return time.Unix(0, ns).UTC()
}

func (b *Backend) Active() int64          { return b.active.Load() }
func (b *Backend) Total() int64           { return b.total.Load() }
func (b *Backend) Bytes() (in, out int64) { return b.bytesIn.Load(), b.bytesOut.Load() }

// AddTraffic records completed connection byte counts.
func (b *Backend) AddTraffic(in, out int64) {
	b.bytesIn.Add(in)
	b.bytesOut.Add(out)
}

// AddBytesIn adds n client->backend bytes live during an active relay.
func (b *Backend) AddBytesIn(n int64) { b.bytesIn.Add(n) }

// AddBytesOut adds n backend->client bytes live during an active relay.
func (b *Backend) AddBytesOut(n int64) { b.bytesOut.Add(n) }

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
	now := time.Now().UTC().UnixNano()
	for _, a := range addrs {
		b := &Backend{Addr: a}
		b.lastChange.Store(now)
		p.backends = append(p.backends, b)
	}
	return p
}

// Backends returns all backends (for the health checker and /status).
func (p *Pool) Backends() []*Backend { return p.backends }

// Acquire picks a healthy backend and increments its active count.
// It returns nil if every backend is DOWN (caller must fail closed).
// Every non-nil result must be paired with exactly one Release.
func (p *Pool) Acquire() *Backend {
	return p.AcquireExcluding(nil)
}

// AcquireExcluding picks a healthy backend not in exclude and increments its active count.
// It returns nil if no untried healthy backend exists.
// Every non-nil result must be paired with exactly one Release.
func (p *Pool) AcquireExcluding(exclude map[*Backend]bool) *Backend {
	p.mu.Lock()
	defer p.mu.Unlock()

	var b *Backend
	if p.leastConn {
		b = p.pickLeastConn(exclude)
	} else {
		b = p.pickRoundRobin(exclude)
	}
	if b != nil {
		b.active.Add(1)
	}
	return b
}

// Release undoes Acquire. Call it with defer so it runs exactly once.
func (p *Pool) Release(b *Backend) { b.active.Add(-1) }

// pickRoundRobin walks forward from p.next and takes the first healthy
// backend not in exclude. DOWN backends are skipped, so traffic cycles over UP ones only.
func (p *Pool) pickRoundRobin(exclude map[*Backend]bool) *Backend {
	n := len(p.backends)
	for i := 0; i < n; i++ {
		idx := (p.next + i) % n
		b := p.backends[idx]
		if !b.Healthy() || exclude[b] {
			continue
		}
		p.next = (idx + 1) % n // next call starts after this one
		return b
	}
	return nil
}

// pickLeastConn takes the healthy, non-excluded backend with the fewest active
// connections. Ties go to the first one found starting from p.next, and
// p.next moves forward every call, so tied backends take turns.
func (p *Pool) pickLeastConn(exclude map[*Backend]bool) *Backend {
	n := len(p.backends)
	var best *Backend
	for i := 0; i < n; i++ {
		b := p.backends[(p.next+i)%n]
		if !b.Healthy() || exclude[b] {
			continue
		}
		if best == nil || b.Active() < best.Active() {
			best = b
		}
	}
	p.next = (p.next + 1) % n
	return best
}
