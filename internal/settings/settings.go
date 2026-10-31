// Package settings holds the user's mockctl choices that survive restarts:
// how traffic reaches mock (the mode) and which hosts are watched.
// They live in <root>/state/config.json.
package settings

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
)

const (
	// ModeCharles: Charles stays the system proxy and forwards to mock
	// through its External Proxy setting.
	ModeCharles = "charles"
	// ModeStandalone: macOS sends traffic straight to mock; Charles is not used.
	ModeStandalone = "standalone"
)

type Config struct {
	Mode string `json:"mode"` // "" until a mode is chosen with `mock setup`
	// Watch lists host patterns that are always decrypted and shown in Traffic.
	Watch []string `json:"watch"`
	// WatchCharles also watches every host in Charles's SSL Proxying list.
	WatchCharles bool `json:"watch_charles"`
	// KeepCredentials keeps cookie and authorization values in the traffic
	// log; by default they are hidden as traffic is captured.
	KeepCredentials bool `json:"keep_credentials"`
}

// Default watches nothing: only hosts with a mock are decrypted. Importing
// Charles's SSL Proxying list is opt-in (`mock watch charles on`).
func Default() Config { return Config{Watch: []string{}} }

type Store struct {
	path string
	mu   sync.Mutex
	cfg  Config
}

func Open(path string) (*Store, error) {
	s := &Store{path: path, cfg: Default()}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &s.cfg); err != nil {
		return nil, fmt.Errorf("%s: %v", path, err)
	}
	if s.cfg.Watch == nil {
		s.cfg.Watch = []string{}
	}
	return s, nil
}

func (s *Store) Get() Config {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.cfg
	c.Watch = slices.Clone(s.cfg.Watch)
	return c
}

// Update applies fn to a copy of the config and saves it if valid.
func (s *Store) Update(fn func(c *Config)) (Config, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.cfg
	c.Watch = slices.Clone(s.cfg.Watch)
	fn(&c)
	c.Watch = CleanHosts(c.Watch)
	switch c.Mode {
	case "", ModeCharles, ModeStandalone:
	default:
		return s.cfg, fmt.Errorf("mode must be %q or %q", ModeCharles, ModeStandalone)
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return s.cfg, err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return s.cfg, err
	}
	if err := os.Rename(tmp, s.path); err != nil {
		return s.cfg, err
	}
	s.cfg = c
	return c, nil
}

// CleanHosts lower-cases, trims and de-duplicates host patterns, keeping order.
func CleanHosts(in []string) []string {
	out := []string{}
	for _, h := range in {
		for _, part := range strings.FieldsFunc(h, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' }) {
			if part = strings.ToLower(strings.TrimSpace(part)); part != "" && !slices.Contains(out, part) {
				out = append(out, part)
			}
		}
	}
	return out
}
