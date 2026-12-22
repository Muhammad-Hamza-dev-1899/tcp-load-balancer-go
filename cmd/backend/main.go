// Command backend runs one controlled test server.
package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net"
	"os"
	"os/signal"
	"syscall"

	"github.com/Muhammad-Hamza-dev-1899/3rd_Semester_CN_Project_TCP_Load_Balancer_and_Health_Checker/internal/backend"
)

func main() {
	// CLI flags let Docker Compose spin up 4 instances of the same binary
	// with different ports and backend IDs (backend-1 .. backend-4).
	listen := flag.String("listen", ":8091", "TCP address to listen on")
	id := flag.String("id", "backend-1", "backend ID reported to clients")
	extra := flag.Duration("extra-delay", 0, "extra service time added to every REQ (slow-backend experiment)")
	flag.Parse()
	if *extra < 0 {
		log.Fatalf("-extra-delay must be >= 0, got %v", *extra)
	}

	// "tcp4" forces IPv4 TCP only (matching the Layer 4 IPv4 project constraint).
	ln, err := net.Listen("tcp4", *listen)
	if err != nil {
		log.Fatalf("listen %s: %v", *listen, err)
	}
	log.Printf("[%s] listening on %s extra_delay=%v", *id, *listen, *extra)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	stopLn := context.AfterFunc(ctx, func() { ln.Close() })
	defer stopLn()

	if err := backend.ServeWithDelay(ln, *id, *extra); err != nil && (!errors.Is(err, net.ErrClosed) || ctx.Err() == nil) {
		log.Fatal(err)
	}
}
