// Package status serves the load balancer's /status JSON endpoint and formats CLI views.
package status

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"text/tabwriter"
	"time"

	"github.com/Muhammad-Hamza-dev-1899/3rd_Semester_CN_Project_TCP_Load_Balancer_and_Health_Checker/internal/pool"
)

const timeFormat = "2006-01-02T15:04:05.000Z"

// Snapshot is the JSON payload returned by GET /status.
type Snapshot struct {
	Algorithm string          `json:"algorithm"`
	Timestamp string          `json:"timestamp"`
	Backends  []BackendStatus `json:"backends"`
}

// BackendStatus holds one backend's health and traffic counters.
type BackendStatus struct {
	Address    string `json:"address"`
	Healthy    bool   `json:"healthy"`
	State      string `json:"state"`
	LastChange string `json:"last_change"`
	Active     int64  `json:"active"`
	Total      int64  `json:"total"`
	BytesIn    int64  `json:"bytes_in"`
	BytesOut   int64  `json:"bytes_out"`
}

// Collect reads a point-in-time Snapshot of p using safe atomic loads.
func Collect(p *pool.Pool, algorithm string) Snapshot {
	bs := p.Backends()
	out := make([]BackendStatus, 0, len(bs))
	for _, b := range bs {
		up := b.Healthy()
		state := "DOWN"
		if up {
			state = "UP"
		}
		in, outBytes := b.Bytes()
		out = append(out, BackendStatus{
			Address:    b.Addr,
			Healthy:    up,
			State:      state,
			LastChange: b.LastChange().UTC().Format(timeFormat),
			Active:     b.Active(),
			Total:      b.Total(),
			BytesIn:    in,
			BytesOut:   outBytes,
		})
	}
	return Snapshot{
		Algorithm: algorithm,
		Timestamp: time.Now().UTC().Format(timeFormat),
		Backends:  out,
	}
}

// Handler returns an http.Handler serving GET /status as JSON.
func Handler(p *pool.Pool, algorithm string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/status", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		_ = enc.Encode(Collect(p, algorithm))
	})
	return mux
}

// WriteTable formats snap into w as an aligned ASCII table.
func WriteTable(w io.Writer, snap Snapshot) error {
	if _, err := fmt.Fprintf(w, "Algorithm: %s   Time: %s\n", snap.Algorithm, snap.Timestamp); err != nil {
		return err
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ADDRESS\tSTATE\tACTIVE\tTOTAL\tBYTES_IN\tBYTES_OUT\tLAST_CHANGE")
	for _, b := range snap.Backends {
		fmt.Fprintf(tw, "%s\t%s\t%d\t%d\t%d\t%d\t%s\n",
			b.Address, b.State, b.Active, b.Total, b.BytesIn, b.BytesOut, b.LastChange)
	}
	return tw.Flush()
}
