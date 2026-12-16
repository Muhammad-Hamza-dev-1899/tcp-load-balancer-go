package status

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Muhammad-Hamza-dev-1899/3rd_Semester_CN_Project_TCP_Load_Balancer_and_Health_Checker/internal/pool"
)

func TestHandlerStatusJSON(t *testing.T) {
	p := pool.New([]string{"172.30.0.11:8091", "172.30.0.12:8092"}, false)
	bs := p.Backends()
	bs[0].SetHealthy(true)
	b := p.Acquire() // acquires bs[0]
	b.MarkServed()
	b.AddBytesIn(120)
	b.AddBytesOut(450)

	h := Handler(p, "round_robin")

	// Reject non-GET requests.
	postReq := httptest.NewRequest(http.MethodPost, "/status", nil)
	postRec := httptest.NewRecorder()
	h.ServeHTTP(postRec, postReq)
	if postRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /status code=%d, want 405", postRec.Code)
	}

	req := httptest.NewRequest(http.MethodGet, "/status", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /status code=%d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Fatalf("Content-Type=%q, want application/json", ct)
	}

	var snap Snapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if snap.Algorithm != "round_robin" || len(snap.Backends) != 2 {
		t.Fatalf("unexpected snapshot: %+v", snap)
	}
	b0, b1 := snap.Backends[0], snap.Backends[1]
	if b0.Address != "172.30.0.11:8091" || b0.State != "UP" || !b0.Healthy ||
		b0.Active != 1 || b0.Total != 1 || b0.BytesIn != 120 || b0.BytesOut != 450 {
		t.Fatalf("unexpected backend-1 status: %+v", b0)
	}
	if b1.Address != "172.30.0.12:8092" || b1.State != "DOWN" || b1.Healthy || b1.Active != 0 {
		t.Fatalf("unexpected backend-2 status: %+v", b1)
	}

	p.Release(b)

	// Verify table rendering includes headers and both addresses.
	var buf bytes.Buffer
	if err := WriteTable(&buf, snap); err != nil {
		t.Fatal(err)
	}
	table := buf.String()
	for _, want := range []string{"ADDRESS", "STATE", "BYTES_IN", "172.30.0.11:8091", "172.30.0.12:8092", "UP", "DOWN"} {
		if !strings.Contains(table, want) {
			t.Fatalf("table missing %q:\n%s", want, table)
		}
	}
}
