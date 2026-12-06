// Command backend runs one controlled test server.
package main

import (
	"flag"
	"log"
	"net"

	"github.com/Muhammad-Hamza-dev-1899/3rd_Semester_CN_Project_TCP_Load_Balancer_and_Health_Checker/internal/backend"
)

func main() {
	// CLI flags let Docker Compose spin up 4 instances of the same binary
	// with different ports and backend IDs (backend-1 .. backend-4).
	listen := flag.String("listen", ":8091", "TCP address to listen on")
	id := flag.String("id", "backend-1", "backend ID reported to clients")
	flag.Parse()

	// "tcp4" forces IPv4 TCP only (matching the Layer 4 IPv4 project constraint).
	ln, err := net.Listen("tcp4", *listen)
	if err != nil {
		log.Fatalf("listen %s: %v", *listen, err)
	}
	log.Printf("[%s] listening on %s", *id, *listen)

	// Serve blocks until the listener fails; log.Fatal prints the error and exits with code 1.
	log.Fatal(backend.Serve(ln, *id))
}
