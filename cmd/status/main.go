// Command status queries the load balancer /status JSON endpoint and prints an aligned table.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/Muhammad-Hamza-dev-1899/3rd_Semester_CN_Project_TCP_Load_Balancer_and_Health_Checker/internal/status"
)

func main() {
	url := flag.String("url", "http://127.0.0.1:9090/status", "load balancer /status URL")
	interval := flag.Duration("interval", 0, "optional refresh interval (e.g. 500ms, 1s); 0 prints once")
	timeout := flag.Duration("timeout", 2*time.Second, "HTTP request timeout")
	flag.Parse()

	client := &http.Client{Timeout: *timeout}
	if *interval <= 0 {
		if err := printOnce(client, *url); err != nil {
			fmt.Fprintf(os.Stderr, "status: %v\n", err)
			os.Exit(1)
		}
		return
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Print immediately, then refresh on each tick until interrupted.
	render := func() {
		fmt.Print("\033[H\033[2J")
		if err := printOnce(client, *url); err != nil {
			fmt.Fprintf(os.Stderr, "status: %v\n", err)
		}
	}
	render()

	ticker := time.NewTicker(*interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			render()
		}
	}
}

func printOnce(client *http.Client, url string) error {
	resp, err := client.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("unexpected HTTP status %s", resp.Status)
	}
	var snap status.Snapshot
	if err := json.NewDecoder(resp.Body).Decode(&snap); err != nil {
		return err
	}
	return status.WriteTable(os.Stdout, snap)
}
