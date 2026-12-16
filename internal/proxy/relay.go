// Package proxy contains the Layer 4 TCP relay.
// A relay is a middleman that forwards raw TCP bytes between two sockets
// without inspecting or interpreting the application payload.
package proxy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Muhammad-Hamza-dev-1899/3rd_Semester_CN_Project_TCP_Load_Balancer_and_Health_Checker/internal/pool"
)

var errNoBackend = errors.New("no untried healthy backend")

// Options configures connection timeouts and retry limits for Serve.
type Options struct {
	ConnectTimeout time.Duration
	IdleTimeout    time.Duration
	MaxRetries     int
}

// Relay copies bytes in both directions concurrently until both sides finish,
// a socket error happens, or no bytes move in either direction for idleTimeout.
// When non-nil, onUp and onDown are invoked live as bytes are written.
// The caller still owns both connections and must Close them.
func Relay(client, backend *net.TCPConn, idleTimeout time.Duration, onUp, onDown func(int64)) (up, down int64) {
	// Track activity relative to start using monotonic time so wall-clock
	// adjustments cannot falsely trigger or delay idle expiration.
	start := time.Now()
	var lastActivity atomic.Int64
	touch := func() {}
	if idleTimeout > 0 {
		touch = func() {
			lastActivity.Store(int64(time.Since(start)))
		}
		done := make(chan struct{})
		defer close(done)
		go watchIdle(client, backend, start, &lastActivity, idleTimeout, done)
	}

	var wg sync.WaitGroup
	wg.Add(2)

	pipe := func(dst, src *net.TCPConn, total *int64, onBytes func(int64)) {
		defer wg.Done()
		buf := make([]byte, 32*1024)
		for {
			nr, rerr := src.Read(buf)
			if nr > 0 {
				touch()
				nw, werr := dst.Write(buf[:nr])
				if nw > 0 {
					*total += int64(nw)
					if onBytes != nil {
						onBytes(int64(nw))
					}
					touch()
				}
				if werr != nil {
					// Closing both sockets unblocks the sibling goroutine immediately.
					client.Close()
					backend.Close()
					return
				}
			}
			if rerr != nil {
				if errors.Is(rerr, io.EOF) {
					// Forward TCP half-close FIN so the peer can still finish sending.
					dst.CloseWrite()
					return
				}
				client.Close()
				backend.Close()
				return
			}
		}
	}

	go pipe(backend, client, &up, onUp)
	go pipe(client, backend, &down, onDown)

	wg.Wait()
	return up, down
}

// watchIdle closes both sockets once neither direction has moved bytes for idleTimeout.
// Using one shared activity timestamp prevents cutting off a long one-way transfer
// and ensures a blocked Write also times out when progress stalls.
func watchIdle(client, backend *net.TCPConn, start time.Time, lastActivity *atomic.Int64, idleTimeout time.Duration, done <-chan struct{}) {
	timer := time.NewTimer(idleTimeout)
	defer timer.Stop()

	for {
		select {
		case <-done:
			return
		case <-timer.C:
			idleFor := time.Since(start) - time.Duration(lastActivity.Load())
			if idleFor >= idleTimeout {
				client.Close()
				backend.Close()
				return
			}
			timer.Reset(idleTimeout - idleFor)
		}
	}
}

// Serve accepts clients on ln and relays each one to a backend chosen by p.
// Temporary accept errors (such as EMFILE) back off briefly instead of killing the LB.
// Canceling ctx closes ln, stops accepting, and waits for active connections to exit.
func Serve(ctx context.Context, ln net.Listener, p *pool.Pool, opts Options) error {
	stop := context.AfterFunc(ctx, func() { ln.Close() })
	defer stop()

	var conns sync.WaitGroup
	defer conns.Wait()

	var tempDelay time.Duration
	for {
		clientConn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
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
			timer := time.NewTimer(tempDelay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil
			case <-timer.C:
			}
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
		conns.Add(1)
		go func() {
			defer conns.Done()
			handle(tcpClient, p, opts)
		}()
	}
}

// handle owns one accepted client connection from backend dial through relay cleanup.
func handle(client *net.TCPConn, p *pool.Pool, opts Options) {
	// Defer client.Close() immediately because the client socket is already open.
	// REMEMBER: Go runs defers in LIFO (reverse) order, so backend.Close() below
	// will run before client.Close() when both connections were established.
	defer client.Close()

	b, backend := dialWithRetries(p, opts.ConnectTimeout, opts.MaxRetries)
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
	up, down := Relay(client, backend, opts.IdleTimeout, b.AddBytesIn, b.AddBytesOut)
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
