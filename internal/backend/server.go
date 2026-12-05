// Package backend implements the controlled test server.
//
// Wire protocol (the first line the client sends picks the mode):
//
//	PING\n                     -> "PONG <id>\n", then close      (health probe)
//	REQ <delay_ms> <bytes>\n   -> wait, "<id>\n" + <bytes> bytes (W1/W2)
//	ECHO\n                     -> "<id>\n", then echo until EOF  (W3)
package backend

import (
	"bufio"
	"fmt"
	"io"
	"log"
	"net"
	"strconv"
	"strings"
	"time"
)

// firstLineTimeout stops a silent client from holding a goroutine forever.
const firstLineTimeout = 5 * time.Second

// Serve accepts connections on ln until ln is closed.
func Serve(ln net.Listener, id string) error {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return err // listener closed
		}
		go handle(conn, id) // one goroutine per connection
	}
}

func handle(conn net.Conn, id string) {
	defer conn.Close() // runs on every exit path

	remote := conn.RemoteAddr().String()
	start := time.Now()

	// bufio.Reader lets us read exactly one line; any extra bytes it
	// buffered stay inside r, so we must keep reading from r (not conn).
	r := bufio.NewReader(conn)
	conn.SetReadDeadline(time.Now().Add(firstLineTimeout))
	line, err := r.ReadString('\n')
	if err != nil {
		log.Printf("[%s] %s bad first line: %v", id, remote, err)
		return
	}
	conn.SetReadDeadline(time.Time{}) // zero time = no deadline

	fields := strings.Fields(line)
	if len(fields) == 0 {
		log.Printf("[%s] %s empty command", id, remote)
		return
	}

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
		time.Sleep(time.Duration(delayMs) * time.Millisecond)
		fmt.Fprintf(conn, "%s\n", id)
		n, err := conn.Write(make([]byte, size))
		log.Printf("[%s] %s REQ delay=%dms sent=%d err=%v dur=%v", id, remote, delayMs, n, err, time.Since(start))

	case "ECHO":
		fmt.Fprintf(conn, "%s\n", id)
		// Copy until the client half-closes (we read EOF).
		n, err := io.Copy(conn, r)
		log.Printf("[%s] %s ECHO bytes=%d err=%v dur=%v", id, remote, n, err, time.Since(start))

	default:
		log.Printf("[%s] %s unknown command %q", id, remote, fields[0])
	}
}
