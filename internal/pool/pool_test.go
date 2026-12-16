package pool

import (
	"sync"
	"testing"
	"time"
)

var addrs = []string{"b1:1", "b2:2", "b3:3", "b4:4"}

// newUp builds a pool with every backend marked UP.
func newUp(leastConn bool) *Pool {
	p := New(addrs, leastConn)
	for _, b := range p.Backends() {
		b.SetHealthy(true)
	}
	return p
}

// F3: 400 sequential picks over 4 healthy backends -> 100 each.
func TestRoundRobinEven(t *testing.T) {
	p := newUp(false)
	count := map[string]int{}
	for i := 0; i < 400; i++ {
		b := p.Acquire()
		count[b.Addr]++
		p.Release(b)
	}
	for _, a := range addrs {
		if count[a] != 100 {
			t.Fatalf("%s got %d, want 100 (all: %v)", a, count[a], count)
		}
	}
}

// RR must skip DOWN backends.
func TestRoundRobinSkipsDown(t *testing.T) {
	p := newUp(false)
	p.Backends()[1].SetHealthy(false) // b2 DOWN
	for i := 0; i < 30; i++ {
		b := p.Acquire()
		if b.Addr == "b2:2" {
			t.Fatal("picked a DOWN backend")
		}
		p.Release(b)
	}
}

// New pools start DOWN; with nothing UP, Acquire must return nil.
func TestAllDownReturnsNil(t *testing.T) {
	for _, lc := range []bool{false, true} {
		if b := New(addrs, lc).Acquire(); b != nil {
			t.Fatalf("leastConn=%v: got %s, want nil", lc, b.Addr)
		}
	}
}

// F4: LC picks the backend with the fewest active connections.
func TestLeastConnPicksLowest(t *testing.T) {
	p := newUp(true)
	held := []*Backend{p.Acquire(), p.Acquire(), p.Acquire()} // 3 backends now busy
	b := p.Acquire()
	if b.Active() != 1 {
		t.Fatalf("expected the idle backend, got %s with active=%d", b.Addr, b.Active())
	}
	for _, h := range held {
		if h == b {
			t.Fatal("picked a busy backend while an idle one existed")
		}
	}
}

// F4: when all are tied, the rotating index spreads picks evenly.
func TestLeastConnTieRotates(t *testing.T) {
	p := newUp(true)
	count := map[string]int{}
	for i := 0; i < 400; i++ {
		b := p.Acquire()
		count[b.Addr]++
		p.Release(b) // back to all-zero: every pick is a tie
	}
	for _, a := range addrs {
		if count[a] != 100 {
			t.Fatalf("%s got %d, want 100 (all: %v)", a, count[a], count)
		}
	}
}

// F2/F4: 200 goroutines acquire/release at once. Run with -race.
// Every active count must be back to exactly 0 afterwards.
func TestConcurrentCountsReturnToZero(t *testing.T) {
	for _, lc := range []bool{false, true} {
		p := newUp(lc)
		var wg sync.WaitGroup
		for i := 0; i < 200; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				b := p.Acquire()
				defer p.Release(b)
				b.MarkServed()
			}()
		}
		wg.Wait()
		var total int64
		for _, b := range p.Backends() {
			if b.Active() != 0 {
				t.Fatalf("leastConn=%v: %s active=%d, want 0", lc, b.Addr, b.Active())
			}
			total += b.Total()
		}
		if total != 200 {
			t.Fatalf("total=%d, want 200", total)
		}
	}
}

func TestLastChangeUpdatesOnlyOnFlip(t *testing.T) {
	p := New([]string{"b1:1"}, false)
	b := p.Backends()[0]
	t0 := b.LastChange()
	if t0.IsZero() {
		t.Fatal("expected initial LastChange to be set")
	}

	time.Sleep(2 * time.Millisecond)
	b.SetHealthy(false) // already DOWN: must not overwrite timestamp
	if !b.LastChange().Equal(t0) {
		t.Fatalf("LastChange moved on no-op SetHealthy(false): %v -> %v", t0, b.LastChange())
	}

	time.Sleep(2 * time.Millisecond)
	b.SetHealthy(true)
	t1 := b.LastChange()
	if !t1.After(t0) {
		t.Fatalf("LastChange did not advance on flip to UP: %v -> %v", t0, t1)
	}

	time.Sleep(2 * time.Millisecond)
	b.SetHealthy(true) // already UP: must not overwrite timestamp
	if !b.LastChange().Equal(t1) {
		t.Fatalf("LastChange moved on no-op SetHealthy(true): %v -> %v", t1, b.LastChange())
	}
}

func TestAcquireExcluding(t *testing.T) {
	for _, lc := range []bool{false, true} {
		p := newUp(lc)
		bs := p.Backends()
		exclude := map[*Backend]bool{bs[0]: true, bs[2]: true}
		got := map[string]int{}
		for i := 0; i < 20; i++ {
			b := p.AcquireExcluding(exclude)
			if b == nil {
				t.Fatalf("leastConn=%v: got nil while 2 backends remain", lc)
			}
			if exclude[b] {
				t.Fatalf("leastConn=%v: picked excluded backend %s", lc, b.Addr)
			}
			got[b.Addr]++
			p.Release(b)
		}
		if len(got) != 2 {
			t.Fatalf("leastConn=%v: expected picks across remaining 2 backends, got %v", lc, got)
		}

		// Excluding every backend must return nil.
		all := map[*Backend]bool{bs[0]: true, bs[1]: true, bs[2]: true, bs[3]: true}
		if b := p.AcquireExcluding(all); b != nil {
			t.Fatalf("leastConn=%v: expected nil when all excluded, got %s", lc, b.Addr)
		}
	}
}
