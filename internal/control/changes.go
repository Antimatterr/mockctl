package control

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Antimatterr/mockctl/internal/flowlog"
	"github.com/Antimatterr/mockctl/internal/plumbing"
	"github.com/Antimatterr/mockctl/internal/settings"
	"github.com/Antimatterr/mockctl/internal/uimocks"
)

// Change is one change made through the API, and who made it. Any program
// running as the user can read the API token, so this record is how such a
// program's changes become visible.
type Change struct {
	Time time.Time `json:"time"`
	What string    `json:"what"`
	// By is "dashboard", or the program that called the API and the ones
	// that started it: "mock (pid 4321) ← zsh (pid 4300) ← node (pid 4200)".
	By   string `json:"by"`
	Path string `json:"path,omitempty"` // the calling program's file
}

const keepChanges = 200

type changeLog struct {
	mu   sync.Mutex
	list []Change
}

// recorded wraps a changing API call: after it succeeds, what it changed and
// who called it are logged, kept, and sent to the dashboard.
func (s *Server) recorded(h func(*http.Request) (any, error)) func(*http.Request) (any, error) {
	return func(r *http.Request) (any, error) {
		by, path := s.caller(r) // now, while the caller's connection is open
		body := peekBody(r)
		v, err := h(r)
		if err == nil {
			s.recordChange(Change{Time: time.Now(), What: describeChange(r, body, v), By: by, Path: path})
		}
		return v, err
	}
}

// caller says who sent r: the dashboard (its session cookie), or the
// program holding the API token, named by its connection.
func (s *Server) caller(r *http.Request) (by, path string) {
	if !s.tokenOK(r) {
		return "dashboard", ""
	}
	if by, path = plumbing.ConnectionClient(r.RemoteAddr, 4); by == "" {
		by = "a program mock can't see (another user's or the system's)"
	}
	return by, path
}

func (s *Server) recordChange(c Change) {
	s.changes.mu.Lock()
	s.changes.list = append(s.changes.list, c)
	if len(s.changes.list) > keepChanges {
		s.changes.list = s.changes.list[len(s.changes.list)-keepChanges:]
	}
	s.changes.mu.Unlock()
	if s.Logf != nil {
		s.Logf("change: %s (by %s)", c.What, c.By)
	}
	if s.Bus != nil {
		s.Bus.Publish("change", c)
	}
}

// Changes lists the recent changes, newest first.
func (s *Server) Changes() []Change {
	s.changes.mu.Lock()
	defer s.changes.mu.Unlock()
	list := slices.Clone(s.changes.list)
	slices.Reverse(list)
	return list
}

// peekBody reads a small JSON body and puts it back for the handler.
func peekBody(r *http.Request) []byte {
	if r.Body == nil {
		return nil
	}
	b, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	r.Body = io.NopCloser(bytes.NewReader(b))
	return b
}

func describeChange(r *http.Request, body []byte, result any) string {
	id := r.PathValue("id")
	m, _ := result.(uimocks.Mock)
	name := func() string {
		if m.Label != "" {
			return fmt.Sprintf("%s %q", m.ID, m.Label)
		}
		return fmt.Sprintf("%s (%s %s%s)", m.ID, orAny(m.Method), m.Host, m.Path)
	}
	switch r.Pattern {
	case "POST /api/login-code":
		return "created a dashboard sign-in link"
	case "POST /api/mocks":
		return "added mock " + name()
	case "PUT /api/mocks/{id}":
		return "changed mock " + name()
	case "POST /api/mocks/{id}/enabled":
		if m.Enabled {
			return "switched on mock " + name()
		}
		return "switched off mock " + name()
	case "DELETE /api/mocks/{id}":
		return "deleted mock " + id
	case "POST /api/macos-proxy":
		res, _ := result.(map[string]any)
		if on, _ := res["on"].(bool); on {
			return "pointed the macOS proxy at mock"
		}
		return "turned the macOS proxy to mock off (settings from before put back)"
	case "PUT /api/mocks/layout":
		return "rearranged the mocks (order and groups)"
	case "POST /api/groups":
		g, _ := result.(uimocks.Group)
		return fmt.Sprintf("created group %s %q", g.ID, g.Name)
	case "PUT /api/groups/{id}":
		g, _ := result.(uimocks.Group)
		return fmt.Sprintf("renamed group %s to %q", g.ID, g.Name)
	case "DELETE /api/groups/{id}":
		return "deleted group " + id + " (its mocks were kept)"
	case "POST /api/groups/{id}/enabled":
		var b struct{ Enabled bool }
		json.Unmarshal(body, &b)
		res, _ := result.(map[string]any)
		n := 0
		if l, ok := res["changed"].([]uimocks.Mock); ok {
			n = len(l)
		}
		return fmt.Sprintf("switched %s group %s (%d mocks)", map[bool]string{true: "on", false: "off"}[b.Enabled], id, n)
	case "PUT /api/settings":
		return "changed settings: " + describeSettings(body)
	case "POST /api/pending/{id}/edit":
		return "edited held flow " + id
	case "POST /api/pending/{id}/resume":
		return "resumed held flow " + id
	case "POST /api/pending/{id}/kill":
		return "killed held flow " + id
	case "POST /api/pending/resume-all":
		return "resumed all held flows"
	case "POST /api/flows/{id}/pin":
		f, _ := result.(flowlog.Summary)
		verb := "unpinned"
		if f.Pinned {
			verb = "pinned"
		}
		return fmt.Sprintf("%s flow %s (%s %s)", verb, f.ID, f.Method, f.URL)
	case "DELETE /api/flows":
		n, _ := result.(map[string]int)
		return fmt.Sprintf("cleared the traffic log (%d flows)", n["cleared"])
	}
	return r.Method + " " + r.URL.Path
}

func describeSettings(body []byte) string {
	var b map[string]json.RawMessage
	if json.Unmarshal(body, &b) != nil {
		return "(unreadable request)"
	}
	onOff := func(raw json.RawMessage) string {
		if string(raw) == "true" {
			return "on"
		}
		return "off"
	}
	var parts []string
	for _, k := range []string{"mode", "watch", "watch_charles", "keep_credentials"} {
		raw, ok := b[k]
		if !ok {
			continue
		}
		switch k {
		case "mode":
			var mode string
			json.Unmarshal(raw, &mode)
			parts = append(parts, "mode "+mode)
		case "watch":
			var hosts []string
			json.Unmarshal(raw, &hosts)
			// as saved: duplicates dropped, lower case
			parts = append(parts, "watched hosts ["+strings.Join(settings.CleanHosts(hosts), ", ")+"]")
		case "watch_charles":
			parts = append(parts, "Charles's hosts watched "+onOff(raw))
		case "keep_credentials":
			parts = append(parts, "credentials kept in the log "+onOff(raw))
		}
	}
	if len(parts) == 0 {
		return "nothing"
	}
	return strings.Join(parts, ", ")
}

func orAny(method string) string {
	if method == "" {
		return "ANY"
	}
	return method
}
