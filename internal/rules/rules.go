// Package rules compiles the dashboard mocks into the matchers the proxy runs
// on every request.
package rules

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
)

// Rule is one compiled mock. Exactly one of Respond, Rewrite or Pause is set.
type Rule struct {
	Key    string // "ui/<mock id>", shown in logs and the dashboard
	Method string // "" matches any method
	Host   string // glob
	Path   string // glob; * stays within a segment, ** crosses "/"

	Respond *Respond // answer without calling the server
	Rewrite *Rewrite // change the request before it is sent
	Pause   string   // "request", "response" or "both": hold for editing

	host, path *Glob
}

type Respond struct {
	Status  int
	Headers map[string]string
	Body    string
}

type Rewrite struct {
	SetHeaders    map[string]string
	RemoveHeaders []string
	Body          *string // nil keeps the original body
}

func (r *Rule) PausesRequest() bool  { return r.Pause == "request" || r.Pause == "both" }
func (r *Rule) PausesResponse() bool { return r.Pause == "response" || r.Pause == "both" }

// Matches tests method, host and path. Paths match case-insensitively:
// servers such as IIS treat /Api and /api as one path, and apps call the
// same endpoint with both spellings.
func (r *Rule) Matches(req *http.Request) bool {
	if r.Method != "" && r.Method != req.Method {
		return false
	}
	p := req.URL.Path
	if p == "" {
		p = "/"
	}
	return r.host.Match(strings.ToLower(req.URL.Hostname())) && r.path.Match(p)
}

func (r *Rule) compile() error {
	n := 0
	if r.Respond != nil {
		n++
	}
	if r.Rewrite != nil {
		n++
	}
	switch r.Pause {
	case "":
	case "request", "response", "both":
		n++
	default:
		return fmt.Errorf("pause must be request, response or both, not %q", r.Pause)
	}
	if n != 1 {
		return errors.New("a rule needs exactly one of respond, rewrite or pause")
	}
	if r.Host == "" || !strings.HasPrefix(r.Path, "/") {
		return errors.New("a rule needs a host and a path starting with /")
	}
	var err error
	if r.host, err = NewHostGlob(r.Host); err != nil {
		return fmt.Errorf("host: %v", err)
	}
	if r.path, err = NewPathGlob(r.Path); err != nil {
		return fmt.Errorf("path: %v", err)
	}
	return nil
}

// Set is an immutable, compiled list of rules in evaluation order.
type Set struct{ rules []*Rule }

func Compile(rules []*Rule) (*Set, error) {
	for _, r := range rules {
		if err := r.compile(); err != nil {
			return nil, fmt.Errorf("%s: %v", r.Key, err)
		}
	}
	return &Set{rules: rules}, nil
}

func (s *Set) Rules() []*Rule {
	if s == nil {
		return nil
	}
	return s.rules
}

// InterceptsHost reports whether any rule may act on host, which decides
// whether its HTTPS traffic is decrypted or tunneled untouched.
func (s *Set) InterceptsHost(host string) bool {
	host = strings.ToLower(host)
	for _, r := range s.Rules() {
		if r.host.Match(host) {
			return true
		}
	}
	return false
}

// NewHostGlob compiles a host pattern (case-insensitive).
func NewHostGlob(pattern string) (*Glob, error) {
	return compileGlob(strings.ToLower(pattern), globPath, true)
}

// NewPathGlob compiles a path pattern (case-insensitive).
func NewPathGlob(pattern string) (*Glob, error) { return compileGlob(pattern, globPath, true) }

// Holder hands the current Set to the proxy without locking, and counts hits.
type Holder struct {
	set  atomic.Pointer[Set]
	Hits *Counters
}

func NewHolder() *Holder {
	h := &Holder{Hits: &Counters{m: map[string]int64{}}}
	h.set.Store(&Set{})
	return h
}

func (h *Holder) Load() *Set   { return h.set.Load() }
func (h *Holder) Store(s *Set) { h.set.Store(s) }

// Counters counts how often each rule was used.
type Counters struct {
	mu sync.Mutex
	m  map[string]int64
}

func (c *Counters) Hit(key string) {
	c.mu.Lock()
	c.m[key]++
	c.mu.Unlock()
}

func (c *Counters) Get(key string) int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.m[key]
}

func (c *Counters) Reset(key string) {
	c.mu.Lock()
	delete(c.m, key)
	c.mu.Unlock()
}
