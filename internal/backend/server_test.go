package backend

import (
	"bufio"
	"bytes"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func startBackend(t *testing.T, id string) string {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go Serve(ln, id)
	return ln.Addr().String()
}

func TestServePingReqEchoAndErrors(t *testing.T) {
	addr := startBackend(t, "backend-unit")

	t.Run("PING", func(t *testing.T) {
		c, err := net.Dial("tcp4", addr)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(2 * time.Second))
		if _, err := c.Write([]byte("PING\n")); err != nil {
			t.Fatal(err)
		}
		line, err := bufio.NewReader(c).ReadString('\n')
		if err != nil || line != "PONG backend-unit\n" {
			t.Fatalf("got %q err=%v", line, err)
		}
	})

	t.Run("REQ", func(t *testing.T) {
		c, err := net.Dial("tcp4", addr)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(2 * time.Second))
		if _, err := c.Write([]byte("REQ 5 256\n")); err != nil {
			t.Fatal(err)
		}
		r := bufio.NewReader(c)
		id, err := r.ReadString('\n')
		if err != nil || id != "backend-unit\n" {
			t.Fatalf("id=%q err=%v", id, err)
		}
		body, err := io.ReadAll(r)
		if err != nil || len(body) != 256 {
			t.Fatalf("len=%d err=%v", len(body), err)
		}
	})

	t.Run("ECHO_with_buffered_payload", func(t *testing.T) {
		c, err := net.Dial("tcp4", addr)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		tcpConn := c.(*net.TCPConn)
		tcpConn.SetDeadline(time.Now().Add(2 * time.Second))

		payload := bytes.Repeat([]byte("abc123"), 500)
		if _, err := tcpConn.Write(append([]byte("ECHO\n"), payload...)); err != nil {
			t.Fatal(err)
		}
		if err := tcpConn.CloseWrite(); err != nil {
			t.Fatal(err)
		}

		r := bufio.NewReader(tcpConn)
		id, err := r.ReadString('\n')
		if err != nil || strings.TrimSpace(id) != "backend-unit" {
			t.Fatalf("id=%q err=%v", id, err)
		}
		echoed, err := io.ReadAll(r)
		if err != nil || !bytes.Equal(echoed, payload) {
			t.Fatalf("echo mismatch len=%d err=%v", len(echoed), err)
		}
	})

	t.Run("extra_delay_slows_REQ_not_PING", func(t *testing.T) {
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		go ServeWithDelay(ln, "backend-slow", 150*time.Millisecond)

		roundTrip := func(cmd string) time.Duration {
			c, err := net.Dial("tcp4", ln.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			c.SetDeadline(time.Now().Add(2 * time.Second))
			t0 := time.Now()
			if _, err := c.Write([]byte(cmd)); err != nil {
				t.Fatal(err)
			}
			if _, err := io.ReadAll(c); err != nil {
				t.Fatal(err)
			}
			return time.Since(t0)
		}
		if d := roundTrip("REQ 10 64\n"); d < 160*time.Millisecond {
			t.Fatalf("REQ with extra delay returned after %v, want >= 160ms", d)
		}
		if d := roundTrip("PING\n"); d > 100*time.Millisecond {
			t.Fatalf("PING should not be delayed, took %v", d)
		}
	})

	t.Run("invalid_commands_close_cleanly", func(t *testing.T) {
		for _, cmd := range []string{"BADCMD\n", "REQ -1 10\n", "REQ 10\n", "\n"} {
			c, err := net.Dial("tcp4", addr)
			if err != nil {
				t.Fatal(err)
			}
			c.SetDeadline(time.Now().Add(2 * time.Second))
			_, _ = c.Write([]byte(cmd))
			buf := make([]byte, 32)
			n, err := c.Read(buf)
			c.Close()
			if err == nil || n != 0 {
				t.Fatalf("cmd %q: expected immediate close, got n=%d err=%v", cmd, n, err)
			}
		}
	})
}
