package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Muhammad-Hamza-dev-1899/3rd_Semester_CN_Project_TCP_Load_Balancer_and_Health_Checker/internal/pool"
	"github.com/Muhammad-Hamza-dev-1899/3rd_Semester_CN_Project_TCP_Load_Balancer_and_Health_Checker/internal/status"
)

func TestPrintOnce(t *testing.T) {
	p := pool.New([]string{"172.30.0.11:8091", "172.30.0.12:8092"}, false)
	p.Backends()[0].SetHealthy(true)
	srv := httptest.NewServer(status.Handler(p, "round_robin"))
	defer srv.Close()

	// Capture stdout from printOnce cleanly.
	oldStdout := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	t.Cleanup(func() { os.Stdout = oldStdout })

	client := &http.Client{Timeout: 2 * time.Second}
	err = printOnce(client, srv.URL+"/status")
	w.Close()
	os.Stdout = oldStdout

	var out bytes.Buffer
	_, _ = out.ReadFrom(r)
	r.Close()

	if err != nil {
		t.Fatalf("printOnce: %v", err)
	}
	text := out.String()
	for _, want := range []string{"Algorithm: round_robin", "172.30.0.11:8091", "UP", "172.30.0.12:8092", "DOWN"} {
		if !strings.Contains(text, want) {
			t.Fatalf("output missing %q:\n%s", want, text)
		}
	}

	// Non-200 HTTP response must return a clear error.
	badSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "nope", http.StatusServiceUnavailable)
	}))
	defer badSrv.Close()
	if err := printOnce(client, badSrv.URL); err == nil {
		t.Fatal("expected error on 503 status")
	}
}
