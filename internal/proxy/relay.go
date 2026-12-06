// Package proxy contains the Layer 4 TCP relay.
// A relay is a middleman that forwards raw TCP bytes between two sockets
// without inspecting or interpreting the application payload.
package proxy

import (
	"io"
	"log"
	"net"
	"sync"
	"time"

	"github.com/Muhammad-Hamza-dev-1899/3rd_Semester_CN_Project_TCP_Load_Balancer_and_Health_Checker/internal/pool"
)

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
func Serve(ln net.Listener, p *pool.Pool, connectTimeout time.Duration) error {
	// Accept loop runs continuously until the listening socket is closed.
	for {
		clientConn, err := ln.Accept()
		if err != nil {
			return err
		}

		// Narrow net.Conn to *net.TCPConn because our relay uses TCP-only CloseWrite().
		tcpClient, ok := clientConn.(*net.TCPConn)
		if !ok {
			clientConn.Close()
			log.Printf("expected *net.TCPConn from listener, got %T", clientConn)
			continue
		}

		// Spawn one goroutine per client so slow connections don't queue other clients.
		go handle(tcpClient, p, connectTimeout)
	}
}

// handle owns one accepted client connection from backend dial through relay cleanup.
func handle(client *net.TCPConn, p *pool.Pool, connectTimeout time.Duration) {
	// Defer client.Close() immediately because the client socket is already open.
	// REMEMBER: Go runs defers in LIFO (reverse) order, so backend.Close() below
	// will run before client.Close() when both connections were established.
	defer client.Close()

	// Acquire = choose a backend AND count it as active, in one locked step.
	b := p.Acquire()
	if b == nil {
		// Every backend is DOWN: fail closed (deferred client.Close() runs now).
		log.Printf("no healthy backend: closing client %s", client.RemoteAddr())
		return
	}
	// defer guarantees the active count goes back down exactly once,
	// whichever return below we leave through (dial error, relay end, ...).
	defer p.Release(b)
	backendAddr := b.Addr

	// Dial backend over IPv4 TCP ("tcp4") with connectTimeout so a dead/blackholed
	// backend cannot stall this goroutine indefinitely.
	backendConn, err := net.DialTimeout("tcp4", backendAddr, connectTimeout)
	if err != nil {
		log.Printf("dial %s: %v", backendAddr, err)
		return // only client.Close() runs here since backend dial failed
	}

	backend, ok := backendConn.(*net.TCPConn)
	if !ok {
		backendConn.Close()
		log.Printf("expected *net.TCPConn for backend %s, got %T", backendAddr, backendConn)
		return
	}
	defer backend.Close()
	b.MarkServed()

	start := time.Now()
	up, down := Relay(client, backend)
	b.AddTraffic(up, down)
	log.Printf("conn %s -> %s done: up=%d down=%d dur=%v",
		client.RemoteAddr(), backendAddr, up, down, time.Since(start))
}
