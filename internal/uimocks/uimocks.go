// Package uimocks stores the mocks created in the dashboard (or with
// `mock mocks add`). They are saved inline in state/mocks.json and compiled
// into the rules the proxy runs.
package uimocks

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Antimatterr/mockctl/internal/events"
	"github.com/Antimatterr/mockctl/internal/rules"
)

const (
	KindResponse = "response" // answer with a pasted response
	KindRequest  = "request"  // change the outgoing request
	KindPause    = "pause"    // hold matching flows for editing
)

// Mock is one dashboard mock (see "Mocks" in docs/api.md).
type Mock struct {
	ID            string            `json:"id"`
	Enabled       bool              `json:"enabled"`
	Kind          string            `json:"kind"`
	Label         string            `json:"label"`
	Method        string            `json:"method"`
	Host          string            `json:"host"`
	Path          string            `json:"path"`
	Status        int               `json:"status,omitempty"`
	Headers       map[string]string `json:"headers,omitempty"`
	RemoveHeaders []string          `json:"remove_headers,omitempty"`
	Body          *string           `json:"body"`
	Phase         string            `json:"phase,omitempty"`
	Group         string            `json:"group,omitempty"` // a group id; "" for none
	Hits          int64             `json:"hits"`
	Created       time.Time         `json:"created"`
	Updated       time.Time         `json:"updated"`
	// ShadowedBy (read-only, worked out on each read) names an earlier
	// switched-on mock of the same kind that matches every request this one
	// does. The first match answers (or holds), so this one never acts while
	// that one is on.
	ShadowedBy string `json:"shadowed_by,omitempty"`
}

// Input is what clients send to create or replace a mock. Enabled is a
// pointer so that a create without it defaults to on.
type Input struct {
	Enabled       *bool             `json:"enabled"`
	Kind          string            `json:"kind"`
	Label         string            `json:"label"`
	Method        string            `json:"method"`
	Host          string            `json:"host"`
	Path          string            `json:"path"`
	Status        int               `json:"status"`
	Headers       map[string]string `json:"headers"`
	RemoveHeaders []string          `json:"remove_headers"`
	Body          *string           `json:"body"`
	Phase         string            `json:"phase"`
	// Group is a group id, or "" for none. Left out (nil), a new mock is in
	// no group and an updated one stays in its group.
	Group *string `json:"group"`

	// Read-only fields clients may echo back; ignored.
	ID         string    `json:"id"`
	Hits       int64     `json:"hits"`
	Created    time.Time `json:"created"`
	Updated    time.Time `json:"updated"`
	ShadowedBy string    `json:"shadowed_by"`
}

var (
	ErrNotFound = errors.New("no such mock")
	// ErrInvalid wraps validation problems (reported as 400).
	ErrInvalid = errors.New("invalid mock")
)

// Response-mock headers that would contradict the body we actually send.
var droppedHeaders = []string{"Content-Length", "Transfer-Encoding", "Content-Encoding", "Connection", "Keep-Alive"}

type Store struct {
	path     string
	holder   *rules.Holder
	bus      *events.Bus
	mu       sync.Mutex
	seq      int
	mocks    []*Mock // in the order they act, which is the order shown
	groups   []*Group
	groupSeq int
}

type fileFormat struct {
	Seq      int      `json:"seq"`
	Mocks    []*Mock  `json:"mocks"`
	GroupSeq int      `json:"group_seq,omitempty"`
	Groups   []*Group `json:"groups,omitempty"`
}

// Open loads path (if it exists) and installs the enabled mocks.
func Open(path string, holder *rules.Holder, bus *events.Bus) (*Store, error) {
	s := &Store{path: path, holder: holder, bus: bus}
	data, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, err
	default:
		var f fileFormat
		if err := json.Unmarshal(data, &f); err != nil {
			return nil, fmt.Errorf("%s: %v", path, err)
		}
		s.seq, s.mocks, s.groupSeq, s.groups = f.Seq, f.Mocks, f.GroupSeq, f.Groups
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.arrangeLocked()
	return s, s.installLocked()
}

func (s *Store) List() []Mock {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Mock, 0, len(s.mocks))
	for _, m := range s.mocks {
		out = append(out, s.withHits(m))
	}
	return out
}

// shadowedBy returns the id of the first mock before m in the list that
// shadows it: switched on, of the same kind (response or pause), and matching
// every request m matches. Only clear cases count: the same method (or any)
// and host and path patterns that equal m's, or match m's when m's are plain
// names without wildcards.
func (s *Store) shadowedBy(m *Mock) string {
	if !m.Enabled || (m.Kind != KindResponse && m.Kind != KindPause) {
		return ""
	}
	for _, e := range s.mocks {
		if e == m {
			return ""
		}
		if e.Enabled && covers(e, m) {
			return e.ID
		}
	}
	return ""
}

func covers(a, b *Mock) bool {
	if a.Kind != b.Kind || (a.Method != "" && !strings.EqualFold(a.Method, b.Method)) {
		return false
	}
	if a.Kind == KindPause && a.Phase != b.Phase && a.Phase != "both" {
		return false // holds another phase
	}
	return globCovers(a.Host, b.Host, rules.NewHostGlob) && globCovers(a.Path, b.Path, rules.NewPathGlob)
}

// globCovers says whether pattern a matches everything pattern b does.
func globCovers(a, b string, compile func(string) (*rules.Glob, error)) bool {
	if strings.EqualFold(a, b) {
		return true
	}
	if strings.ContainsAny(b, "*?") {
		return false // b is itself a pattern: not worth proving
	}
	g, err := compile(a)
	return err == nil && g.Match(b)
}

func (s *Store) Counts() (total, enabled int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, m := range s.mocks {
		if m.Enabled {
			enabled++
		}
	}
	return len(s.mocks), enabled
}

func (s *Store) Create(in Input) (Mock, error) {
	m, err := normalize(in)
	if err != nil {
		return Mock{}, err
	}
	m.Enabled = in.Enabled == nil || *in.Enabled
	m.Created = time.Now().UTC()
	m.Updated = m.Created
	s.mu.Lock()
	defer s.mu.Unlock()
	if in.Group != nil && *in.Group != "" && s.findGroup(*in.Group) == nil {
		return Mock{}, invalid("group %q is unknown", *in.Group)
	}
	s.seq++
	m.ID = fmt.Sprintf("m%d", s.seq)
	s.mocks = append(s.mocks, m)
	if in.Group != nil {
		s.setGroupLocked(m, *in.Group) // to the end of that group
	}
	return s.commitLocked(m)
}

// Update replaces a mock's definition, keeping its id and creation time.
func (s *Store) Update(id string, in Input) (Mock, error) {
	m, err := normalize(in)
	if err != nil {
		return Mock{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	old := s.find(id)
	if old == nil {
		return Mock{}, fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	m.ID, m.Created, m.Updated = old.ID, old.Created, time.Now().UTC()
	m.Enabled = old.Enabled
	if in.Enabled != nil {
		m.Enabled = *in.Enabled
	}
	m.Group = old.Group
	if in.Group != nil && *in.Group != "" && s.findGroup(*in.Group) == nil {
		return Mock{}, invalid("group %q is unknown", *in.Group)
	}
	*old = *m
	if in.Group != nil {
		s.setGroupLocked(old, *in.Group)
	}
	s.holder.Hits.Reset(key(id)) // the definition changed: count from zero
	return s.commitLocked(old)
}

func (s *Store) SetEnabled(id string, on bool) (Mock, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.find(id)
	if m == nil {
		return Mock{}, fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	m.Enabled = on
	m.Updated = time.Now().UTC()
	return s.commitLocked(m)
}

func (s *Store) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.mocks, func(m *Mock) bool { return m.ID == id })
	if i < 0 {
		return fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	s.mocks = slices.Delete(s.mocks, i, i+1)
	s.holder.Hits.Reset(key(id))
	_, err := s.commitLocked(nil)
	return err
}

func key(id string) string { return "ui/" + id }

func (s *Store) find(id string) *Mock {
	for _, m := range s.mocks {
		if m.ID == id {
			return m
		}
	}
	return nil
}

// withHits is a mock as clients see it: with its hit count, and what shadows it.
func (s *Store) withHits(m *Mock) Mock {
	c := *m
	c.Hits = s.holder.Hits.Get(key(m.ID))
	c.ShadowedBy = s.shadowedBy(m)
	return c
}

// commitLocked saves the file, reinstalls the rules and notifies listeners.
func (s *Store) commitLocked(changed *Mock) (Mock, error) {
	data, err := json.MarshalIndent(fileFormat{Seq: s.seq, Mocks: s.mocks, GroupSeq: s.groupSeq, Groups: s.groups}, "", "  ")
	if err != nil {
		return Mock{}, err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return Mock{}, err
	}
	if err := os.Rename(tmp, s.path); err != nil {
		return Mock{}, err
	}
	if err := s.installLocked(); err != nil {
		return Mock{}, err
	}
	s.bus.Publish("mocks", struct{}{})
	if changed == nil {
		return Mock{}, nil
	}
	return s.withHits(changed), nil
}

func (s *Store) installLocked() error {
	var list []*rules.Rule
	for _, m := range s.mocks {
		if m.Enabled {
			list = append(list, m.rule())
		}
	}
	set, err := rules.Compile(list)
	if err != nil {
		return err
	}
	s.holder.Store(set)
	return nil
}

func (m *Mock) rule() *rules.Rule {
	r := &rules.Rule{Key: key(m.ID), Method: m.Method, Host: m.Host, Path: m.Path}
	switch m.Kind {
	case KindResponse:
		body := ""
		if m.Body != nil {
			body = *m.Body
		}
		r.Respond = &rules.Respond{Status: m.Status, Headers: m.Headers, Body: body}
	case KindRequest:
		r.Rewrite = &rules.Rewrite{SetHeaders: m.Headers, RemoveHeaders: m.RemoveHeaders, Body: m.Body}
	case KindPause:
		r.Pause = m.Phase
	}
	return r
}

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, a...))
}

// normalize validates input and fills defaults. It also compiles the mock as
// a rule, so a mock that is accepted can always be installed.
func normalize(in Input) (*Mock, error) {
	m := &Mock{
		Kind:          strings.ToLower(strings.TrimSpace(in.Kind)),
		Label:         strings.TrimSpace(in.Label),
		Method:        strings.ToUpper(strings.TrimSpace(in.Method)),
		Host:          strings.ToLower(strings.TrimSpace(in.Host)),
		Path:          strings.TrimSpace(in.Path),
		Status:        in.Status,
		RemoveHeaders: in.RemoveHeaders,
		Body:          in.Body,
		Phase:         strings.ToLower(strings.TrimSpace(in.Phase)),
	}
	if m.Kind == "" {
		m.Kind = KindResponse
	}
	if m.Method == "ANY" || m.Method == "*" {
		m.Method = ""
	}
	if m.Host == "" {
		return nil, invalid("host is required (e.g. api.example.com or *.example.com)")
	}
	if !strings.HasPrefix(m.Path, "/") {
		return nil, invalid("path must start with / (e.g. /api/items)")
	}
	if i := strings.IndexByte(m.Path, '?'); i >= 0 {
		m.Path = m.Path[:i] // queries are not matched
	}
	if len(in.Headers) > 0 {
		m.Headers = map[string]string{}
		for k, v := range in.Headers {
			if k = strings.TrimSpace(k); k != "" {
				m.Headers[http.CanonicalHeaderKey(k)] = strings.TrimSpace(v)
			}
		}
	}
	if m.Kind != KindPause && m.Phase != "" {
		return nil, invalid("phase only applies to pause mocks")
	}
	switch m.Kind {
	case KindResponse:
		if len(m.RemoveHeaders) > 0 {
			return nil, invalid("remove_headers only applies to request mocks")
		}
		if m.Status == 0 {
			m.Status = http.StatusOK
		}
		if m.Status < 100 || m.Status > 999 {
			return nil, invalid("status %d is not a valid HTTP status", m.Status)
		}
		for _, h := range droppedHeaders {
			delete(m.Headers, h)
		}
	case KindRequest:
		if m.Status != 0 {
			return nil, invalid("status only applies to response mocks")
		}
		if len(m.Headers) == 0 && len(m.RemoveHeaders) == 0 && m.Body == nil {
			return nil, invalid("a request mock must change something: headers, remove_headers or body")
		}
	case KindPause:
		if m.Phase == "" {
			m.Phase = "request"
		}
		if m.Status != 0 || len(m.Headers) > 0 || len(m.RemoveHeaders) > 0 || m.Body != nil {
			return nil, invalid("a pause mock only has a match and a phase (request, response or both)")
		}
	default:
		return nil, invalid("kind must be %q, %q or %q", KindResponse, KindRequest, KindPause)
	}
	if len(m.Headers) == 0 {
		m.Headers = nil
	}
	if _, err := rules.Compile([]*rules.Rule{m.rule()}); err != nil {
		return nil, invalid("%v", err)
	}
	return m, nil
}
