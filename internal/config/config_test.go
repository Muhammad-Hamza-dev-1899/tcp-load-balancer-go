package config

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const valid = `
listen_addr: ":8080"
status_addr: ":9090"
algorithm: least_conn
backends: ["127.0.0.1:8091", "127.0.0.1:8092"]
health:
  inter: 500ms
  timeout: 300ms
  fall: 3
  rise: 2
  probe_mode: tcp_connect
connect_timeout: 1s
idle_timeout: 10s
max_retries: 2
`

func TestValid(t *testing.T) {
	cfg, err := Parse([]byte(valid))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Algorithm != LeastConn || cfg.IdleTimeout != 10*time.Second ||
		cfg.Health.Inter != 500*time.Millisecond || len(cfg.Backends) != 2 {
		t.Fatalf("decoded wrong: %+v", cfg)
	}
}

// Only backends given: everything else must take the spec defaults.
func TestDefaults(t *testing.T) {
	cfg, err := Parse([]byte(`backends: ["b1:8091"]`))
	if err != nil {
		t.Fatal(err)
	}
	want := defaults()
	want.Backends = []string{"b1:8091"}
	if cfg.Algorithm != want.Algorithm || cfg.Health != want.Health ||
		cfg.ConnectTimeout != want.ConnectTimeout || cfg.IdleTimeout != want.IdleTimeout ||
		cfg.MaxRetries != want.MaxRetries || cfg.ListenAddr != want.ListenAddr {
		t.Fatalf("got %+v, want %+v", cfg, want)
	}
}

// Table-driven test: each row is one bad config and a piece of the
// error message we expect to see.
func TestInvalid(t *testing.T) {
	cases := []struct {
		name, yaml, wantErr string
	}{
		{"no backends", `algorithm: round_robin`, "at least one backend"},
		{"bad algorithm", `{algorithm: random, backends: ["b:1"]}`, "algorithm"},
		{"duplicate backend", `backends: ["b:1", "b:1"]`, "duplicate"},
		{"backend missing host", `backends: [":8091"]`, "host is required"},
		{"backend whitespace host", `backends: [" b:8091"]`, "whitespace"},
		{"missing port", `backends: ["b"]`, "backends[0]"},
		{"port out of range", `backends: ["b:70000"]`, "1-65535"},
		{"timeout >= inter", `{backends: ["b:1"], health: {inter: 300ms, timeout: 300ms}}`, "shorter than"},
		{"zero fall", `{backends: ["b:1"], health: {fall: 0}}`, "fall"},
		{"bad probe mode", `{backends: ["b:1"], health: {probe_mode: icmp}}`, "probe_mode"},
		{"negative retries", `{backends: ["b:1"], max_retries: -1}`, "max_retries"},
		{"bad duration", `{backends: ["b:1"], connect_timeout: soon}`, "parse config"},
		{"empty yaml", ``, "parse config"},
		{"typo key", `{backends: ["b:1"], algoritm: least_conn}`, "algoritm"},
		{"same addrs", `{backends: ["b:1"], listen_addr: ":80", status_addr: ":80"}`, "must differ"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(tc.yaml))
			if err == nil {
				t.Fatal("expected an error, got nil")
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error %q does not mention %q", err, tc.wantErr)
			}
		})
	}
}

func TestRepoConfigsValid(t *testing.T) {
	files, err := filepath.Glob("../../configs/*.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("expected config files in configs/*.yaml")
	}
	for _, f := range files {
		t.Run(filepath.Base(f), func(t *testing.T) {
			if _, err := Load(f); err != nil {
				t.Fatalf("Load(%s): %v", f, err)
			}
		})
	}
}
