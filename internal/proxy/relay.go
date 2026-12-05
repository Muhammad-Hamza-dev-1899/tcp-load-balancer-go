// Package proxy contains the Layer 4 relay: it forwards raw TCP bytes
// without interpreting the application payload.
// A relay is a middleman that copies TCP bytes. It does not interpret application data.
// It reads bytes from one socket and writes them to the other.
package proxy

import (
	"io"
	"log"
	"net"
	"sync"
	"time"
)

// Relay copies bytes in both directions until both sides are done.
// It returns bytes client->backend (up) and backend->client (down).
// The caller still owns both connections and must Close them.
func Relay(client, backend *net.TCPConn) (up, down int64) {
	// note that both client and backend are pointers to TCP connections

	// A goroutine is Go's version of a lightweight thread, it is a
	// function that runs concurrently (independently and alongside)
	//  other functions in your program.
	// WaitGroup tracks all running goroutines
	var wg sync.WaitGroup
	wg.Add(2) // preparing to wait for 2 goroutines

	// pipe copies src->dst. When src says EOF ("I'm done sending"),
	// we pass that on with CloseWrite (sends FIN) but keep reading the
	// other direction. That is TCP half-close.
	// So we create a function literal (also called closure). It is a
	// local function and its name is on the left of := (in our case, name
	// is pipe)
	pipe := func(dst, src *net.TCPConn, n *int64) {
		// In order to cleanup the goroutines (i.e. marking them as complete)
		// after this function's call ends, we defer it so that regardless of
		// error or success the goroutine gets marked completed and we
		// can proceed further
		defer wg.Done()

		var err error
		// io.Copy(dst, src) repeatedly reads bytes from src and writes the
		// bytes to dst until EOF (meaning the source application has
		// finished sending) or error
		*n, err = io.Copy(dst, src)
		if err != nil {
			// A real error (reset, etc.): kill both so the other
			// goroutine unblocks too. No goroutine is left behind.
			client.Close()
			backend.Close()
			// Before this return gets called in case of error, the deferred
			// statement wg.Done() gets called
			return
		}
		// Else if no error, then src no longer wishes to send any request
		// to the dst so we want to send a "FIN" from dst to the backend
		// for that, we call dst.CloseWrite()
		dst.CloseWrite()

		// Why not simply call dst.Close() because doing so closes both the
		// recieving and the sending directions, and the backend may still
		// need to send its response back (echo) to the client.
	}

	// Now, we call the goroutines, one for client -> backend
	// and other for backend -> client

	// NOTE: the go keyword makes the function run concurrently
	// Here we copy bytes from client to backend and store byte count in up
	go pipe(backend, client, &up)
	// Here we copy bytes from backend to client and store bytes in down
	go pipe(client, backend, &down)
	wg.Wait() // wg.Wait() waits until wg.Done() called twice (because we
	// are dealing with 2 goroutines)
	// each goroutine writes only its own counter, so no race
	return up, down
}

// Serve accepts clients on ln and relays each one to backendAddr.
// M1: a single fixed backend. Balancing comes in M3.
func Serve(ln net.Listener, backendAddr string, connectTimeout time.Duration) error {
	// ln is listener on the load balancer port
	// NOTE: that this for loop keeps accepting clients, while dealing with existing
	// clients concurrently (at the same time) until and unless we get error due to
	// maybe the listening socket being closed
	for {
		// Accept() waits for client to connect
		// When client connects, it returns the connected client socket
		// and error (if any)
		connectedClientSocket, err := ln.Accept()
		// IF erorr
		if err != nil {
			return err
		}
		// else if no error
		// NOTE: that we convert the general connection to a TCP connection
		// because in this project we are only interested in TCP.
		go handle(connectedClientSocket.(*net.TCPConn), backendAddr, connectTimeout)
		// We do a goroutine because we want the current client to be handled separately
		// from others to prevent queuing
	}
}

// The handle function is handed a client connection which is accepted and then this function
// take cares of that connection from start to end
func handle(client *net.TCPConn, backendAddr string, connectTimeout time.Duration) {
	defer client.Close()

	// We call the net.DialTimeout(..) in which we specify "tcp4" which opens a
	// TCP IPv4 connection from LoadBalancer to the Backend
	backendConn, err := net.DialTimeout("tcp4", backendAddr, connectTimeout)

	// If error, backend refuses or cannot be reached:
	if err != nil {
		log.Printf("dial %s: %v", backendAddr, err)
		// Now deferred statement client.Close() run before return
		return
	}

	backend := backendConn.(*net.TCPConn)

	defer backend.Close()

	start := time.Now()

	up, down := Relay(client, backend)
	log.Printf("conn %s -> %s done: up=%d down=%d dur=%v",
		client.RemoteAddr(), backendAddr, up, down, time.Since(start))

	// One thing to note is that we deferred only client.Close() and not together with
	// backend.Close(). Because initally only Client TCP connection was established.
	// If the backend dial fails (i.e. net.DialTimeout("tcp4", backendAddr, connectionTimeout))
	// then since we failed to make the backend TCP connection in the first place, so
	// we only have to close the client TCP connection.
	// REMEMBER: Go executes deferred calls in reverse order:
	// backend.Close() runs before client.Close().
}
