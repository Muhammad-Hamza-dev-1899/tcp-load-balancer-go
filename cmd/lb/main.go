// Command lb is the Layer 4 TCP load balancer.
package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/Muhammad-Hamza-dev-1899/3rd_Semester_CN_Project_TCP_Load_Balancer_and_Health_Checker/internal/config"
	"github.com/Muhammad-Hamza-dev-1899/3rd_Semester_CN_Project_TCP_Load_Balancer_and_Health_Checker/internal/health"
	"github.com/Muhammad-Hamza-dev-1899/3rd_Semester_CN_Project_TCP_Load_Balancer_and_Health_Checker/internal/pool"
	"github.com/Muhammad-Hamza-dev-1899/3rd_Semester_CN_Project_TCP_Load_Balancer_and_Health_Checker/internal/proxy"
	"github.com/Muhammad-Hamza-dev-1899/3rd_Semester_CN_Project_TCP_Load_Balancer_and_Health_Checker/internal/status"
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

	// Open IPv4 TCP listeners before launching goroutines so port conflicts fail fast.
	ln, err := net.Listen("tcp4", cfg.ListenAddr)
	if err != nil {
		log.Fatalf("listen %s: %v", cfg.ListenAddr, err)
	}
	statusLn, err := net.Listen("tcp4", cfg.StatusAddr)
	if err != nil {
		ln.Close()
		log.Fatalf("listen status %s: %v", cfg.StatusAddr, err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	p := pool.New(cfg.Backends, cfg.Algorithm == config.LeastConn)

	// Start HTTP /status server.
	httpSrv := &http.Server{
		Handler:           status.Handler(p, cfg.Algorithm),
		ReadHeaderTimeout: 2 * time.Second,
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		if err := httpSrv.Serve(statusLn); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("status server error: %v", err)
		}
	}()

	// Start active health checks; backends stay DOWN until rise probes succeed.
	wg.Add(1)
	go func() {
		defer wg.Done()
		health.New(p, cfg.Health).Run(ctx)
	}()

	log.Printf("lb listening on %s, status on %s (%s over %d backends)",
		cfg.ListenAddr, cfg.StatusAddr, cfg.Algorithm, len(cfg.Backends))

	opts := proxy.Options{
		ConnectTimeout: cfg.ConnectTimeout,
		IdleTimeout:    cfg.IdleTimeout,
		MaxRetries:     cfg.MaxRetries,
	}
	serveErr := make(chan error, 1)
	go func() {
		serveErr <- proxy.Serve(ctx, ln, p, opts)
	}()

	select {
	case err := <-serveErr:
		stop()
		shutdownStatus(httpSrv)
		wg.Wait()
		if err != nil {
			log.Fatal(err)
		}
	case <-ctx.Done():
		log.Println("signal received; shutting down gracefully")
		shutdownStatus(httpSrv)
		wg.Wait()
		select {
		case err := <-serveErr:
			if err != nil {
				log.Printf("proxy shutdown: %v", err)
			}
		case <-time.After(3 * time.Second):
			log.Println("graceful drain timed out; exiting")
		}
	}
}

func shutdownStatus(srv *http.Server) {
	sdCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = srv.Shutdown(sdCtx)
}
