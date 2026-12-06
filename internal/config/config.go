// Package config loads and validates the load balancer's YAML config.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Config mirrors configs/lb.yaml.
// The `yaml:"..."` struct tags tell yaml.v3 which YAML key fills each Go field,
// and yaml.v3 automatically parses strings like "500ms" or "60s" into time.Duration.
type Config struct {
	ListenAddr     string        `yaml:"listen_addr"`
	StatusAddr     string        `yaml:"status_addr"`
	Algorithm      string        `yaml:"algorithm"`
	Backends       []string      `yaml:"backends"`
	Health         Health        `yaml:"health"`
	ConnectTimeout time.Duration `yaml:"connect_timeout"` // e.g. "1s" -> 1 * time.Second
	IdleTimeout    time.Duration `yaml:"idle_timeout"`
	MaxRetries     int           `yaml:"max_retries"`
}

// Health holds the active health-check settings.
type Health struct {
	Inter     time.Duration `yaml:"inter"`      // fixed period between probe ticks
	Timeout   time.Duration `yaml:"timeout"`    // max wait for a single probe reply
	Fall      int           `yaml:"fall"`       // consecutive failures before DOWN
	Rise      int           `yaml:"rise"`       // consecutive successes before UP
	ProbeMode string        `yaml:"probe_mode"` // "app" (PING/PONG) or "tcp_connect"
}

// Algorithm and probe-mode values allowed in the YAML file.
const (
	RoundRobin = "round_robin"
	LeastConn  = "least_conn"

	ProbeApp        = "app"
	ProbeTCPConnect = "tcp_connect"
)

// defaults returns a Config pre-filled with the spec's default values.
// Because we decode into this struct, any key the user omits keeps its default.
func defaults() Config {
	return Config{
		ListenAddr: ":8080",
		StatusAddr: ":9090",
		Algorithm:  RoundRobin,
		Health: Health{
			Inter:     500 * time.Millisecond,
			Timeout:   300 * time.Millisecond,
			Fall:      3,
			Rise:      2,
			ProbeMode: ProbeApp,
		},
		ConnectTimeout: 1 * time.Second,
		IdleTimeout:    60 * time.Second,
		MaxRetries:     2,
	}
}

// Load reads, decodes, and validates the YAML config file at path.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(data)
}

// Parse decodes and validates raw YAML bytes.
// Splitting Parse from Load lets unit tests pass YAML strings directly without temp files.
func Parse(data []byte) (*Config, error) {
	cfg := defaults()
	dec := yaml.NewDecoder(bytes.NewReader(data))
	// KnownFields(true) rejects unknown keys (e.g. a typo like "algoritm:")
	// instead of silently ignoring them and falling back to defaults.
	dec.KnownFields(true)
	if err := dec.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("invalid config: %w", err)
	}
	return &cfg, nil
}

// Validate checks every config rule and collects all problems at once
// so the user sees every invalid field in one startup error.
func (c *Config) Validate() error {
	var errs []error
	bad := func(format string, args ...any) {
		errs = append(errs, fmt.Errorf(format, args...))
	}

	// Listen/status sockets allow an empty host (e.g. ":8080" binds all interfaces).
	if err := checkAddr(c.ListenAddr, false); err != nil {
		bad("listen_addr: %v", err)
	}
	if err := checkAddr(c.StatusAddr, false); err != nil {
		bad("status_addr: %v", err)
	}
	if c.ListenAddr == c.StatusAddr {
		bad("listen_addr and status_addr must differ")
	}

	if c.Algorithm != RoundRobin && c.Algorithm != LeastConn {
		bad("algorithm: %q must be %q or %q", c.Algorithm, RoundRobin, LeastConn)
	}

	if len(c.Backends) == 0 {
		bad("backends: at least one backend is required")
	}
	seen := map[string]bool{}
	for i, b := range c.Backends {
		// Backends are dial targets, so require an explicit host (e.g. "127.0.0.1:8091").
		if err := checkAddr(b, true); err != nil {
			bad("backends[%d]: %v", i, err)
		}
		if seen[b] {
			bad("backends[%d]: duplicate %q", i, b)
		}
		seen[b] = true
	}

	h := c.Health
	if h.Inter <= 0 {
		bad("health.inter must be > 0")
	}
	if h.Timeout <= 0 {
		bad("health.timeout must be > 0")
	}
	// Probe timeout must be shorter than the interval so probes don't pile up on each tick.
	if h.Timeout >= h.Inter {
		bad("health.timeout (%v) must be shorter than health.inter (%v)", h.Timeout, h.Inter)
	}
	if h.Fall < 1 {
		bad("health.fall must be >= 1")
	}
	if h.Rise < 1 {
		bad("health.rise must be >= 1")
	}
	if h.ProbeMode != ProbeApp && h.ProbeMode != ProbeTCPConnect {
		bad("health.probe_mode: %q must be %q or %q", h.ProbeMode, ProbeApp, ProbeTCPConnect)
	}

	if c.ConnectTimeout <= 0 {
		bad("connect_timeout must be > 0")
	}
	if c.IdleTimeout <= 0 {
		bad("idle_timeout must be > 0")
	}
	if c.MaxRetries < 0 {
		bad("max_retries must be >= 0")
	}

	// errors.Join returns nil when errs is empty, or combines all errors into one.
	return errors.Join(errs...)
}

// checkAddr verifies "host:port" (or ":port" when requireHost is false) with port in 1..65535.
func checkAddr(addr string, requireHost bool) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("%q: %v", addr, err)
	}
	if host != strings.TrimSpace(host) {
		return fmt.Errorf("%q: host has leading or trailing whitespace", addr)
	}
	if requireHost && host == "" {
		return fmt.Errorf("%q: host is required", addr)
	}
	p, err := strconv.Atoi(port)
	if err != nil || p < 1 || p > 65535 {
		return fmt.Errorf("%q: port must be 1-65535", addr)
	}
	return nil
}
