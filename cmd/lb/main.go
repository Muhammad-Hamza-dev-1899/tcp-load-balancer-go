// Command lb is the Layer 4 TCP load balancer.
// M3: balances across all backends with round_robin or least_conn.
package main

import (
	"flag"
	"log"
	"net"

	"github.com/Muhammad-Hamza-dev-1899/3rd_Semester_CN_Project_TCP_Load_Balancer_and_Health_Checker/internal/config"
	"github.com/Muhammad-Hamza-dev-1899/3rd_Semester_CN_Project_TCP_Load_Balancer_and_Health_Checker/internal/pool"
	"github.com/Muhammad-Hamza-dev-1899/3rd_Semester_CN_Project_TCP_Load_Balancer_and_Health_Checker/internal/proxy"
)

func main() {
	// Default to lb.local.yaml so running `go run ./cmd/lb` on the host
	// works out of the box against Docker backends on 127.0.0.1:8091-8094.
	path := flag.String("config", "configs/lb.local.yaml", "path to YAML config")
	flag.Parse()

	// Fail fast at startup: reject missing files, typos, or invalid values
	// before opening any listening socket.
	cfg, err := config.Load(*path)
	if err != nil {
		log.Fatal(err) // prints the validation error and exits with code 1
	}
	log.Printf("config ok: algorithm=%s backends=%v probe=%s",
		cfg.Algorithm, cfg.Backends, cfg.Health.ProbeMode)

	// Open the IPv4 TCP listening socket on cfg.ListenAddr (e.g. ":8080").
	ln, err := net.Listen("tcp4", cfg.ListenAddr)
	if err != nil {
		log.Fatalf("listen %s: %v", cfg.ListenAddr, err)
	}
	p := pool.New(cfg.Backends, cfg.Algorithm == config.LeastConn)
	// TEMPORARY (M3 only): no health checker yet, so mark every backend UP.
	// M4 deletes this loop; backends will then start DOWN until probes pass.
	for _, b := range p.Backends() {
		b.SetHealthy(true)
	}
	log.Printf("lb listening on %s (%s over %d backends)", cfg.ListenAddr, cfg.Algorithm, len(cfg.Backends))

	// cfg.IdleTimeout is validated in M2 and will be enforced inside proxy in M5.
	log.Fatal(proxy.Serve(ln, p, cfg.ConnectTimeout))
}
