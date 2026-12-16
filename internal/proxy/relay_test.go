package proxy

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/Muhammad-Hamza-dev-1899/3rd_Semester_CN_Project_TCP_Load_Balancer_and_Health_Checker/internal/backend"
)

// listen on a random free port (":0") so tests never collide.
func listen(t *testing.T) net.Listener {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	return ln
}

// TestEcho10MB: client -> LB -> backend ECHO -> LB -> client.
// The 10 MB that comes back must have the same SHA-256 as what we sent.
func TestEcho10MB(t *testing.T) {
	bln := listen(t)
	go backend.Serve(bln, "backend-test")

	lln := listen(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go Serve(ctx, lln, upPool(false, bln.Addr().String()), Options{ConnectTimeout: time.Second, MaxRetries: 2})

	payload := make([]byte, 10<<20) // 10 MiB
	rand.Read(payload)
	want := sha256.Sum256(payload)

	c, err := net.Dial("tcp4", lln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	conn := c.(*net.TCPConn)
	conn.SetDeadline(time.Now().Add(30 * time.Second))

	// Send "ECHO\n" and all 10 MiB together, then half-close.
	// Writing in a separate goroutine avoids deadlock: if we wrote all 10 MiB before
	// reading anything, the kernel TCP send/recv buffers would fill up and block both sides.
	writeErr := make(chan error, 1)
	go func() {
		_, err := conn.Write(append([]byte("ECHO\n"), payload...))
		if err == nil {
			err = conn.CloseWrite() // half-close: "I'm done sending, still waiting for echo"
		}
		writeErr <- err
	}()

	r := bufio.NewReader(conn)
	id, err := r.ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(id) != "backend-test" {
		t.Fatalf("backend id = %q", id)
	}

	h := sha256.New()
	n, err := io.Copy(h, r) // stops at EOF when backend's FIN comes back through the LB
	if err != nil {
		t.Fatal(err)
	}
	if err := <-writeErr; err != nil {
		t.Fatal(err)
	}
	if n != int64(len(payload)) {
		t.Fatalf("got %d bytes, want %d", n, len(payload))
	}
	if !bytes.Equal(h.Sum(nil), want[:]) {
		t.Fatal("SHA-256 mismatch")
	}
}

// TestReqThroughLB checks the W1/W2 request-response wire mode end-to-end
// through the relay: "REQ <delay_ms> <bytes>\n" -> "<id>\n" + <bytes> bytes.
func TestReqThroughLB(t *testing.T) {
	bln := listen(t)
	go backend.Serve(bln, "backend-req")

	lln := listen(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go Serve(ctx, lln, upPool(false, bln.Addr().String()), Options{ConnectTimeout: time.Second, MaxRetries: 2})

	c, err := net.Dial("tcp4", lln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))

	if _, err := c.Write([]byte("REQ 10 4096\n")); err != nil {
		t.Fatal(err)
	}

	r := bufio.NewReader(c)
	id, err := r.ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(id) != "backend-req" {
		t.Fatalf("backend id = %q", id)
	}

	body, err := io.ReadAll(r) // backend closes after writing 4096 bytes -> EOF propagates through LB
	if err != nil {
		t.Fatal(err)
	}
	if len(body) != 4096 {
		t.Fatalf("got %d bytes, want 4096", len(body))
	}
}

// TestPing checks the health-probe reply directly on the backend.
func TestPing(t *testing.T) {
	bln := listen(t)
	go backend.Serve(bln, "backend-test")

	c, err := net.Dial("tcp4", bln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.Write([]byte("PING\n"))
	line, err := bufio.NewReader(c).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	if line != "PONG backend-test\n" {
		t.Fatalf("got %q", line)
	}
}
