// Command lb is the Layer 4 TCP load balancer.
// M1: relays every client to one backend given by -backend.
package main

import (
	"flag"
	"log"
	"net"
	"time"

	"github.com/group17/tcp-lb/internal/proxy"
)

func main() {
	listen := flag.String("listen", ":8080", "client-facing TCP address")
	backendAddr := flag.String("backend", "127.0.0.1:8091", "backend address")
	flag.Parse()

	ln, err := net.Listen("tcp4", *listen)
	if err != nil {
		log.Fatalf("listen %s: %v", *listen, err)
	}
	log.Printf("lb listening on %s -> %s", *listen, *backendAddr)
	log.Fatal(proxy.Serve(ln, *backendAddr, time.Second))
}
