// Package backend implements the controlled Layer 4 test server.
//
// Wire protocol (the first line the client sends tells the backend how to behave):
//
//	PING\n                     -> "PONG <id>\n", then close      (health probe)
//	REQ <delay_ms> <bytes>\n   -> wait, "<id>\n" + <bytes> bytes (W1/W2)
//	ECHO\n                     -> "<id>\n", then echo until EOF  (W3)
package backend

import (
	"bufio" // Buffers socket reads so we can cleanly read one command line ('\n')
	"fmt"
	"io" // For io.Copy (streams bytes until EOF or error)
	"log"
	"net"
	"strconv"
	"strings"
	"time"
)

// firstLineTimeout stops a silent client (one that connects but sends nothing)
// from holding a goroutine and socket open forever.
const firstLineTimeout = 5 * time.Second

// Serve accepts incoming connections on ln in a loop until ln is closed.
func Serve(ln net.Listener, id string) error {
	return ServeWithDelay(ln, id, 0)
}

// ServeWithDelay is Serve with a fixed extra service time added to every REQ.
// It makes one backend deliberately slower for the changed-load experiment
// (approved scenario S2: "one backend made slower, +200 ms"). PING probes and
// ECHO streams are not delayed, so health checks keep passing.
func ServeWithDelay(ln net.Listener, id string, extraDelay time.Duration) error {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return err // listener was closed
		}
		// Handle each client in its own goroutine so slow clients don't block new ones.
		go handle(conn, id, extraDelay)
	}
}

func handle(conn net.Conn, id string, extraDelay time.Duration) {
	defer conn.Close() // runs on every return path (error or normal exit)

	remote := conn.RemoteAddr().String() // client's IP:source_port
	start := time.Now()

	// bufio.Reader reads up to '\n', but it may read extra payload bytes past '\n'
	// into its internal buffer. Any code that reads further (like ECHO) MUST read
	// from r (not raw conn), otherwise those buffered bytes would be lost!
	r := bufio.NewReader(conn)
	conn.SetReadDeadline(time.Now().Add(firstLineTimeout))
	line, err := r.ReadString('\n')
	if err != nil {
		log.Printf("[%s] %s bad first line: %v", id, remote, err)
		return
	}
	// Command arrived safely; clear the deadline so long ECHO streams don't time out.
	conn.SetReadDeadline(time.Time{}) // zero time = no deadline

	fields := strings.Fields(line)
	if len(fields) == 0 {
		log.Printf("[%s] %s empty command", id, remote)
		return
	}

	// e.g. line = "REQ 50 4096\n" -> fields = []string{"REQ", "50", "4096"}, fields[0] = "REQ"
	switch fields[0] {
	case "PING":
		fmt.Fprintf(conn, "PONG %s\n", id)
		return // probes are not logged: they arrive every 500ms

	case "REQ":
		if len(fields) != 3 {
			log.Printf("[%s] %s bad REQ: %q", id, remote, line)
			return
		}
		delayMs, err1 := strconv.Atoi(fields[1])
		size, err2 := strconv.Atoi(fields[2])
		if err1 != nil || err2 != nil || delayMs < 0 || size < 0 {
			log.Printf("[%s] %s bad REQ args: %q", id, remote, line)
			return
		}

		// Simulate backend processing time by sleeping this goroutine only
		// (other client goroutines keep running concurrently).
		time.Sleep(time.Duration(delayMs)*time.Millisecond + extraDelay)

		// Send backend ID first; if client disconnected during sleep, bail out
		// before allocating the response payload.
		if _, err := fmt.Fprintf(conn, "%s\n", id); err != nil {
			log.Printf("[%s] %s REQ header write err=%v dur=%v", id, remote, err, time.Since(start))
			return
		}
		n, err := conn.Write(make([]byte, size))
		log.Printf("[%s] %s REQ delay=%dms extra=%v sent=%d err=%v dur=%v", id, remote, delayMs, extraDelay, n, err, time.Since(start))

	case "ECHO":
		if _, err := fmt.Fprintf(conn, "%s\n", id); err != nil {
			log.Printf("[%s] %s ECHO header write err=%v dur=%v", id, remote, err, time.Since(start))
			return
		}
		// NOTE: read from r (not conn) so any payload bytes buffered after "ECHO\n"
		// are included. io.Copy stops when the client half-closes (FIN -> EOF).
		n, err := io.Copy(conn, r)
		log.Printf("[%s] %s ECHO bytes=%d err=%v dur=%v", id, remote, n, err, time.Since(start))

	default:
		log.Printf("[%s] %s unknown command %q", id, remote, fields[0])
	}
}
