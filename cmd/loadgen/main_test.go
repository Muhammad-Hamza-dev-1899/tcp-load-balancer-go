package main

import (
	"context"
	"encoding/csv"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Muhammad-Hamza-dev-1899/3rd_Semester_CN_Project_TCP_Load_Balancer_and_Health_Checker/internal/backend"
	"github.com/Muhammad-Hamza-dev-1899/3rd_Semester_CN_Project_TCP_Load_Balancer_and_Health_Checker/internal/pool"
	"github.com/Muhammad-Hamza-dev-1899/3rd_Semester_CN_Project_TCP_Load_Balancer_and_Health_Checker/internal/proxy"
)

func startLB(t *testing.T, id string) string {
	t.Helper()
	bln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { bln.Close() })
	go backend.Serve(bln, id)

	p := pool.New([]string{bln.Addr().String()}, false)
	p.Backends()[0].SetHealthy(true)

	lln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go proxy.Serve(ctx, lln, p, proxy.Options{
		ConnectTimeout: time.Second,
		IdleTimeout:    5 * time.Second,
		MaxRetries:     1,
	})
	return lln.Addr().String()
}

func TestW1AndCSVThroughLB(t *testing.T) {
	addr := startLB(t, "backend-1")
	csvPath := filepath.Join(t.TempDir(), "w1.csv")
	opts := options{
		mode:        "P1",
		workload:    "W1",
		target:      addr,
		concurrency: 4,
		requests:    12,
		seed:        42,
		outPath:     csvPath,
		dialTimeout: 2 * time.Second,
		ioTimeout:   10 * time.Second,
	}
	if err := validateOptions(&opts); err != nil {
		t.Fatal(err)
	}
	recs, elapsed, err := runLoad(opts)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeCSV(csvPath, recs); err != nil {
		t.Fatal(err)
	}

	sum := summarize(opts, recs, elapsed)
	if sum.ok != 12 || sum.failed != 0 || sum.perBackend["backend-1"] != 12 {
		t.Fatalf("unexpected summary: %+v", sum)
	}

	f, err := os.Open(csvPath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	rows, err := csv.NewReader(f).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 13 {
		t.Fatalf("got %d CSV rows (want header + 12)", len(rows))
	}
	if rows[1][7] != "ok" || rows[1][4] != "backend-1" || rows[1][6] != "4106" {
		t.Fatalf("unexpected row[1]: %v", rows[1])
	}
}

func TestW3EchoThroughLB(t *testing.T) {
	addr := startLB(t, "backend-w3")
	opts := options{
		mode:        "P1",
		workload:    "W3",
		target:      addr,
		concurrency: 2,
		requests:    2,
		seed:        99,
		dialTimeout: 2 * time.Second,
		ioTimeout:   30 * time.Second,
	}
	recs, _, err := runLoad(opts)
	if err != nil {
		t.Fatal(err)
	}
	for i, r := range recs {
		if r.outcome != "ok" {
			t.Fatalf("req %d failed: %s", i, r.errMsg)
		}
		if r.bytesSent != int64(len("ECHO\n")+w3Bytes) {
			t.Fatalf("req %d bytesSent=%d", i, r.bytesSent)
		}
	}
}

func TestTruncatedEOFFails(t *testing.T) {
	// Fake backend sends header + only 100 bytes instead of 4096, then closes cleanly (EOF).
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				buf := make([]byte, 64)
				conn.Read(buf)
				conn.Write([]byte("backend-short\n"))
				conn.Write(make([]byte, 100))
			}(c)
		}
	}()

	rec := runReq(ln.Addr().String(), time.Second, 2*time.Second, 0, w12Bytes)
	if rec.outcome != "error" || !strings.Contains(rec.errMsg, "short body") {
		t.Fatalf("expected short body error on truncated EOF, got %+v", rec)
	}
}

func TestW2SeedReproducibility(t *testing.T) {
	g1 := newDelayGen("W2", 12345)
	g2 := newDelayGen("W2", 12345)
	for i := 0; i < 50; i++ {
		d1, d2 := g1.nextMs(), g2.nextMs()
		if d1 != d2 {
			t.Fatalf("step %d: %d != %d", i, d1, d2)
		}
		if d1 != 50 && (d1 < 2000 || d1 > 5000) {
			t.Fatalf("delay out of W2 range: %d", d1)
		}
	}
}
