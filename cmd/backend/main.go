// Command backend runs one controlled test server.
package main

import (
	"flag"
	"log"
	"net"

	"github.com/group17/tcp-lb/internal/backend"
)

func main() {
	listen := flag.String("listen", ":8091", "TCP address to listen on")
	id := flag.String("id", "backend-1", "backend ID reported to clients")
	flag.Parse()

	ln, err := net.Listen("tcp4", *listen)
	if err != nil {
		log.Fatalf("listen %s: %v", *listen, err)
	}
	log.Printf("[%s] listening on %s", *id, *listen)
	log.Fatal(backend.Serve(ln, *id))
}
