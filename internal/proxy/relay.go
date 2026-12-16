// Package proxy contains the Layer 4 TCP relay.
// A relay is a middleman that forwards raw TCP bytes between two sockets
// without inspecting or interpreting the application payload.
package proxy

import (
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"sync"
	"time"

	"github.com/Muhammad-Hamza-dev-1899/3rd_Semester_CN_Project_TCP_Load_Balancer_and_Health_Checker/internal/pool"
)

var errNoBackend = errors.New("no untried healthy backend")

// Relay copies bytes in both directions concurrently until both sides finish.
// It returns bytes copied client->backend (up) and backend->client (down).
// The caller still owns both connections and must Close them.
func Relay(client, backend *net.TCPConn) (up, down int64) {
	// A goroutine is Go's lightweight thread; WaitGroup lets us wait until both
	// directions (2 goroutines) finish before returning.
	var wg sync.WaitGroup
	wg.Add(2)

	// pipe is a closure (local function literal) that copies src -> dst.
	// When src hits EOF (sender called CloseWrite / sent FIN), we forward that
	// half-close with dst.CloseWrite() instead of dst.Close(), because the other
	// direction may still be sending response bytes back.
	pipe := func(dst, src *net.TCPConn, n *int64) {
		// defer runs wg.Done() on every exit path (normal EOF or error) so wg.Wait() never hangs.
		defer wg.Done()

		var err error
		*n, err = io.Copy(dst, src)
		if err != nil {
			// A real socket error (e.g. connection reset): close both sockets so
			// the sibling goroutine unblocks immediately instead of leaking.
			// Close() on *net.TCPConn is thread-safe and safe to call more than once.
			client.Close()
			backend.Close()
			return
		}

		// Clean EOF from src: forward FIN to dst (TCP half-close).
		// Why not dst.Close()? Close() tears down both reading and writing, which
		// would cut off any response the other side hasn't finished sending yet.
		dst.CloseWrite()
	}

	// Run both directions concurrently: client->backend (&up) and backend->client (&down).
	// Each goroutine writes only to its own counter variable, so there is no data race.
	go pipe(backend, client, &up)
	go pipe(client, backend, &down)

	wg.Wait() // blocks until both goroutines call wg.Done()
	return up, down
}

// Serve accepts clients on ln and relays each one to a backend chosen by p.
// Temporary accept errors (such as EMFILE) back off briefly instead of killing the LB;
// Serve returns only when ln is closed.
func Serve(ln net.Listener, p *pool.Pool, connectTimeout time.Duration, maxRetries int) error {
	var tempDelay time.Duration
	for {
		clientConn, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return err
			}
			// Exponential backoff (5ms..200ms) avoids spinning the CPU on EMFILE.
			if tempDelay == 0 {
				tempDelay = 5 * time.Millisecond
			} else {
				tempDelay *= 2
				if tempDelay > 200*time.Millisecond {
					tempDelay = 200 * time.Millisecond
				}
			}
			log.Printf("accept error (%v); retrying in %v", err, tempDelay)
			time.Sleep(tempDelay)
			continue
		}
		tempDelay = 0

		// Narrow net.Conn to *net.TCPConn because our relay uses TCP-only CloseWrite().
		tcpClient, ok := clientConn.(*net.TCPConn)
		if !ok {
			clientConn.Close()
			log.Printf("expected *net.TCPConn from listener, got %T", clientConn)
			continue
		}

		// Spawn one goroutine per client so slow connections don't queue other clients.
		go handle(tcpClient, p, connectTimeout, maxRetries)
	}
}

// handle owns one accepted client connection from backend dial through relay cleanup.
func handle(client *net.TCPConn, p *pool.Pool, connectTimeout time.Duration, maxRetries int) {
	// Defer client.Close() immediately because the client socket is already open.
	// REMEMBER: Go runs defers in LIFO (reverse) order, so backend.Close() below
	// will run before client.Close() when both connections were established.
	defer client.Close()

	b, backend := dialWithRetries(p, connectTimeout, maxRetries)
	if b == nil {
		log.Printf("no reachable backend: closing client %s", client.RemoteAddr())
		return
	}
	// Ownership of the active lease and backend socket is now fixed for this connection:
	// exactly one Release and one Close run when handle exits.
	defer p.Release(b)
	defer backend.Close()

	b.MarkServed()
	start := time.Now()
	up, down := Relay(client, backend)
	b.AddTraffic(up, down)
	log.Printf("conn %s -> %s done: up=%d down=%d dur=%v",
		client.RemoteAddr(), b.Addr, up, down, time.Since(start))
}

// dialWithRetries attempts up to 1 + maxRetries distinct healthy backends before
// any client bytes are read or forwarded.
func dialWithRetries(p *pool.Pool, connectTimeout time.Duration, maxRetries int) (*pool.Backend, *net.TCPConn) {
	tried := make(map[*pool.Backend]bool)
	for attempt := 0; attempt <= maxRetries; attempt++ {
		b, conn, err := dialOne(p, tried, connectTimeout)
		if err == nil {
			return b, conn
		}
		if b == nil {
			break
		}
		tried[b] = true
		log.Printf("dial %s failed (attempt %d/%d): %v", b.Addr, attempt+1, maxRetries+1, err)
	}
	return nil, nil
}

// dialOne acquires one untried healthy backend and dials it.
// If dialing fails, dialOne releases b itself; on success, ownership transfers to the caller.
func dialOne(p *pool.Pool, tried map[*pool.Backend]bool, connectTimeout time.Duration) (*pool.Backend, *net.TCPConn, error) {
	b := p.AcquireExcluding(tried)
	if b == nil {
		return nil, nil, errNoBackend
	}
	handedOff := false
	defer func() {
		if !handedOff {
			p.Release(b)
		}
	}()

	// Dial backend over IPv4 TCP ("tcp4") with connectTimeout so a dead/blackholed
	// backend cannot stall this goroutine indefinitely.
	backendConn, err := net.DialTimeout("tcp4", b.Addr, connectTimeout)
	if err != nil {
		return b, nil, err
	}
	tcpBackend, ok := backendConn.(*net.TCPConn)
	if !ok {
		backendConn.Close()
		return b, nil, fmt.Errorf("expected *net.TCPConn for backend %s, got %T", b.Addr, backendConn)
	}
	handedOff = true
	return b, tcpBackend, nil
}
