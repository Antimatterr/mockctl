// Package control serves the HTTP API used by the `mock` CLI and the
// dashboard. See docs/api.md for the contract.
package control

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Antimatterr/mockctl/internal/engine"
	"github.com/Antimatterr/mockctl/internal/events"
	"github.com/Antimatterr/mockctl/internal/flowlog"
	"github.com/Antimatterr/mockctl/internal/hold"
	"github.com/Antimatterr/mockctl/internal/httpmsg"
	"github.com/Antimatterr/mockctl/internal/settings"
	"github.com/Antimatterr/mockctl/internal/uimocks"
)

type Server struct {
	Holds  *hold.Registry
	Flows  *flowlog.Log
	Engine *engine.Engine
	Mocks  *uimocks.Store
	Bus    *events.Bus
	// Settings holds the mode and watched hosts; ApplyWatch re-applies the
	// watched hosts after a change, CharlesHosts lists Charles's SSL hosts.
	Settings     *settings.Store
	ApplyWatch   func()
	CharlesHosts func() []string
	Web          fs.FS // the built dashboard: index.html and assets/

	Token       string
	Version     string
	ProxyAddr   string
	ControlAddr string
	Upstream    string
	CA          string
	Started     time.Time
	// PortsHeldBy is "launchd" when launchd holds the ports for mock (they
	// stay taken if it crashes), or "mock" when it listens itself.
	PortsHeldBy string
	// Logf, if set, logs every change made through the API and who made it.
	Logf func(format string, args ...any)
	// MacOSProxy reports where macOS sends traffic; SetMacOSProxy points its
	// HTTPS proxy at mock, or puts back the settings from before mock, and
	// returns what changed. Nil: the dashboard can't change it.
	MacOSProxy    func() MacOSProxy
	SetMacOSProxy func(on bool) ([]string, error)

	sess       *sessions
	changes    changeLog
	dashboards atomic.Int64 // dashboards connected to the event stream
}

// errBadRequest marks client mistakes so they are reported as 400.
type errBadRequest struct{ error }

func badRequest(format string, a ...any) error { return errBadRequest{fmt.Errorf(format, a...)} }

func (s *Server) Handler() http.Handler {
	s.sess = newSessions()
	mux := http.NewServeMux()
	api := func(pattern string, h func(*http.Request) (any, error)) {
		if !strings.HasPrefix(pattern, "GET ") {
			h = s.recorded(h) // every change says who made it
		}
		mux.Handle(pattern, s.requireAuth(false, jsonHandler(h)))
	}
	mux.Handle("POST /api/login-code", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.tokenOK(r) { // only holders of the token file may create sessions
			http.Error(w, `{"error":"X-Mock-Token required"}`, http.StatusUnauthorized)
			return
		}
		jsonHandler(s.recorded(s.loginCode)).ServeHTTP(w, r)
	}))
	api("GET /api/changes", func(*http.Request) (any, error) { return map[string]any{"changes": s.Changes()}, nil })
	mux.HandleFunc("GET /login", s.login)
	api("GET /api/status", s.status)
	api("GET /api/mocks", func(*http.Request) (any, error) {
		return map[string]any{"mocks": s.Mocks.List(), "groups": s.Mocks.Groups()}, nil
	})
	api("PUT /api/mocks/layout", s.mockLayout)
	api("POST /api/groups", s.groupCreate)
	api("PUT /api/groups/{id}", s.groupRename)
	api("DELETE /api/groups/{id}", func(r *http.Request) (any, error) { return ok(s.Mocks.DeleteGroup(r.PathValue("id"))) })
	api("POST /api/groups/{id}/enabled", s.groupEnabled)
	api("POST /api/mocks", s.mockCreate)
	api("PUT /api/mocks/{id}", s.mockUpdate)
	api("POST /api/mocks/{id}/enabled", s.mockEnabled)
	api("DELETE /api/mocks/{id}", func(r *http.Request) (any, error) { return ok(s.Mocks.Delete(r.PathValue("id"))) })
	api("GET /api/settings", func(*http.Request) (any, error) { return s.settingsView(), nil })
	api("PUT /api/settings", s.settingsUpdate)
	api("GET /api/flows", s.flowList)
	api("GET /api/flows/{id}", s.flowGet)
	api("DELETE /api/flows", func(*http.Request) (any, error) { return map[string]int{"cleared": s.Flows.Clear()}, nil })
	api("POST /api/flows/{id}/pin", s.flowPin)
	api("POST /api/macos-proxy", s.setMacOSProxy)
	api("GET /api/pending", func(*http.Request) (any, error) { return map[string]any{"pending": s.Holds.List()}, nil })
	api("GET /api/pending/{id}", func(r *http.Request) (any, error) { return s.Holds.Get(r.PathValue("id")) })
	api("POST /api/pending/{id}/edit", s.pendingEdit)
	api("POST /api/pending/{id}/resume", func(r *http.Request) (any, error) { return ok(s.Holds.Resume(r.PathValue("id"))) })
	api("POST /api/pending/{id}/kill", func(r *http.Request) (any, error) { return ok(s.Holds.Kill(r.PathValue("id"))) })
	api("POST /api/pending/resume-all", func(*http.Request) (any, error) { return map[string]int{"resumed": s.Holds.ResumeAll()}, nil })
	api("GET /api/wait", s.wait)
	mux.Handle("GET /api/events", s.requireAuth(true, http.HandlerFunc(s.events)))
	mux.HandleFunc("GET /{$}", s.index)
	mux.HandleFunc("GET /assets/", s.asset)
	return s.checkHost(securityHeaders(mux))
}

func ok(err error) (any, error) {
	if err != nil {
		return nil, err
	}
	return map[string]bool{"ok": true}, nil
}

func jsonHandler(h func(*http.Request) (any, error)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		v, err := h(r)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		if err != nil {
			w.WriteHeader(statusFor(err))
			json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		if v == nil {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		json.NewEncoder(w).Encode(v)
	})
}

func statusFor(err error) int {
	var br errBadRequest
	switch {
	case errors.As(err, &br):
		return http.StatusBadRequest
	case errors.Is(err, uimocks.ErrInvalid):
		return http.StatusBadRequest
	case errors.Is(err, hold.ErrNotFound), errors.Is(err, errNotFound), errors.Is(err, uimocks.ErrNotFound):
		return http.StatusNotFound
	}
	return http.StatusInternalServerError
}

var errNotFound = errors.New("not found")

func decode(r *http.Request, v any) error {
	dec := json.NewDecoder(io.LimitReader(r.Body, 64<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil && !errors.Is(err, io.EOF) {
		return badRequest("invalid JSON body: %v", err)
	}
	return nil
}

// checkHost rejects requests whose Host is not this machine, which stops DNS
// rebinding attacks from web pages. It also rejects requests sent by any web
// page other than the dashboard: browsers name the sending page in an Origin
// header (on cross-origin requests, and on same-origin POST, PUT and DELETE),
// while the CLI sends none. This matters because SameSite cookies ignore
// ports, so any app served from 127.0.0.1 or localhost counts as same-site.
func (s *Server) checkHost(next http.Handler) http.Handler {
	_, port, _ := net.SplitHostPort(s.ControlAddr)
	hosts := map[string]bool{"127.0.0.1:" + port: true, "localhost:" + port: true, "[::1]:" + port: true}
	origins := map[string]bool{}
	for h := range hosts {
		origins["http://"+h] = true
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !hosts[r.Host] {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		// "null" (a sandboxed page or a file:// page) is refused too.
		if o, sent := r.Header["Origin"]; sent && (len(o) != 1 || !origins[o[0]]) {
			http.Error(w, "forbidden origin", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) index(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if !s.sessionOK(r) {
		w.WriteHeader(http.StatusUnauthorized)
		io.WriteString(w, lockedPage("You are not signed in to the mockctl dashboard."))
		return
	}
	page, err := fs.ReadFile(s.Web, "index.html")
	if err != nil {
		http.Error(w, "The dashboard is not built into this binary: run `make build` (it builds web/ first).", http.StatusServiceUnavailable)
		return
	}
	nonce := newNonce()
	w.Header().Set("Content-Security-Policy", pagePolicy(nonce))
	w.Write(withNonce(page, nonce))
}

// asset serves the dashboard's JS and CSS. Vite puts a content hash in every
// file name, so a file never changes and browsers may keep it for good.
func (s *Server) asset(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/")
	if st, err := fs.Stat(s.Web, name); err != nil || st.IsDir() {
		http.NotFound(w, r) // also: no directory listings
		return
	}
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	http.ServeFileFS(w, r, s.Web, name)
}

// MacOSProxy is where macOS sends web traffic: "direct" or host:port.
type MacOSProxy struct {
	HTTPS      string `json:"https"`
	HTTP       string `json:"http"`
	ToMock     bool   `json:"to_mock"`      // HTTPS goes to mock
	HTTPToMock bool   `json:"http_to_mock"` // plain HTTP too
}

type Status struct {
	Version      string    `json:"version"`
	ProxyAddr    string    `json:"proxy_addr"`
	ControlAddr  string    `json:"control_addr"`
	PortsHeldBy  string    `json:"ports_held_by"`
	Upstream     string    `json:"upstream"`
	CA           string    `json:"ca"`
	Mode         string    `json:"mode"`
	StartedAt    time.Time `json:"started_at"`
	Pending      int       `json:"pending"`
	Flows        int64     `json:"flows"`
	Watching     []string  `json:"watching"`
	MocksTotal   int       `json:"mocks_total"`
	MocksEnabled int       `json:"mocks_enabled"`
	// Refused lists hosts whose clients refused mock's certificate.
	Refused []engine.Refusal `json:"refused"`
	// Dashboards counts the dashboards open right now.
	Dashboards int64 `json:"dashboards"`
	// MacOSProxy is where macOS sends traffic (absent when not known).
	MacOSProxy *MacOSProxy `json:"macos_proxy,omitempty"`
	Pinned     int         `json:"pinned"` // pinned flows
}

func (s *Server) status(*http.Request) (any, error) {
	total, enabled := s.Mocks.Counts()
	var mp *MacOSProxy
	if s.MacOSProxy != nil {
		p := s.MacOSProxy()
		mp = &p
	}
	return Status{
		Version: s.Version, ProxyAddr: s.ProxyAddr, ControlAddr: s.ControlAddr, PortsHeldBy: s.PortsHeldBy, Upstream: s.Upstream, CA: s.CA,
		Mode: s.Settings.Get().Mode, StartedAt: s.Started, Pending: s.Holds.Count(), Flows: s.Flows.Total(),
		Watching: s.Engine.Watching(), MocksTotal: total, MocksEnabled: enabled, Refused: s.Engine.Refused(),
		Dashboards: s.dashboards.Load(), Pinned: s.Flows.Pinned(), MacOSProxy: mp,
	}, nil
}

type settingsView struct {
	settings.Config
	CharlesHosts []string `json:"charles_hosts"`
}

func (s *Server) settingsView() settingsView {
	v := settingsView{Config: s.Settings.Get(), CharlesHosts: s.CharlesHosts()}
	if v.CharlesHosts == nil {
		v.CharlesHosts = []string{}
	}
	return v
}

func (s *Server) settingsUpdate(r *http.Request) (any, error) {
	var b struct {
		Mode         *string   `json:"mode"`
		Watch        *[]string `json:"watch"`
		WatchCharles *bool     `json:"watch_charles"`
		Keep         *bool     `json:"keep_credentials"`
	}
	if err := decode(r, &b); err != nil {
		return nil, err
	}
	_, err := s.Settings.Update(func(c *settings.Config) {
		if b.Mode != nil {
			c.Mode = *b.Mode
		}
		if b.Watch != nil {
			c.Watch = *b.Watch
		}
		if b.WatchCharles != nil {
			c.WatchCharles = *b.WatchCharles
		}
		if b.Keep != nil {
			c.KeepCredentials = *b.Keep
		}
	})
	if err != nil {
		return nil, badRequest("%v", err)
	}
	s.ApplyWatch()
	return s.settingsView(), nil
}

func (s *Server) mockLayout(r *http.Request) (any, error) {
	var b struct {
		Groups []string             `json:"groups"`
		Mocks  []uimocks.LayoutItem `json:"mocks"`
	}
	if err := decode(r, &b); err != nil {
		return nil, err
	}
	if err := s.Mocks.Layout(b.Groups, b.Mocks); err != nil {
		return nil, err
	}
	return map[string]any{"mocks": s.Mocks.List(), "groups": s.Mocks.Groups()}, nil
}

func (s *Server) groupCreate(r *http.Request) (any, error) {
	var b struct {
		Name string `json:"name"`
	}
	if err := decode(r, &b); err != nil {
		return nil, err
	}
	return s.Mocks.CreateGroup(b.Name)
}

func (s *Server) groupRename(r *http.Request) (any, error) {
	var b struct {
		Name string `json:"name"`
	}
	if err := decode(r, &b); err != nil {
		return nil, err
	}
	return s.Mocks.RenameGroup(r.PathValue("id"), b.Name)
}

func (s *Server) groupEnabled(r *http.Request) (any, error) {
	var b struct {
		Enabled *bool `json:"enabled"`
	}
	if err := decode(r, &b); err != nil {
		return nil, err
	}
	if b.Enabled == nil {
		return nil, badRequest(`send {"enabled": true} or {"enabled": false}`)
	}
	changed, err := s.Mocks.SetGroupEnabled(r.PathValue("id"), *b.Enabled)
	if err != nil {
		return nil, err
	}
	return map[string]any{"changed": changed}, nil
}

func (s *Server) mockCreate(r *http.Request) (any, error) {
	var in uimocks.Input
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	return s.Mocks.Create(in)
}

func (s *Server) mockUpdate(r *http.Request) (any, error) {
	var in uimocks.Input
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	return s.Mocks.Update(r.PathValue("id"), in)
}

func (s *Server) mockEnabled(r *http.Request) (any, error) {
	var b struct {
		Enabled *bool `json:"enabled"`
	}
	if err := decode(r, &b); err != nil {
		return nil, err
	}
	if b.Enabled == nil {
		return nil, badRequest(`send {"enabled": true|false}`)
	}
	return s.Mocks.SetEnabled(r.PathValue("id"), *b.Enabled)
}

func (s *Server) flowList(r *http.Request) (any, error) {
	var since int64
	limit := 500
	if v := r.URL.Query().Get("since"); v != "" {
		if _, err := fmt.Sscan(v, &since); err != nil {
			return nil, badRequest("since must be a number")
		}
	}
	if v := r.URL.Query().Get("limit"); v != "" {
		if _, err := fmt.Sscan(v, &limit); err != nil {
			return nil, badRequest("limit must be a number")
		}
	}
	flows, last := s.Flows.List(since, limit)
	return map[string]any{"flows": flows, "last_seq": last}, nil
}

func (s *Server) flowGet(r *http.Request) (any, error) {
	d, found := s.Flows.Get(r.PathValue("id"))
	if !found {
		return nil, fmt.Errorf("%w: flow %s is not in the log", errNotFound, r.PathValue("id"))
	}
	return d, nil
}

// setMacOSProxy turns the macOS proxy to mock on or off, in standalone mode
// only: in Charles mode Charles is the proxy, and before a mode is chosen (a
// dev server, say) mock must not repoint the Mac.
func (s *Server) setMacOSProxy(r *http.Request) (any, error) {
	var b struct {
		On *bool `json:"on"`
	}
	if err := decode(r, &b); err != nil {
		return nil, err
	}
	if b.On == nil {
		return nil, badRequest(`send {"on": true} or {"on": false}`)
	}
	if s.SetMacOSProxy == nil {
		return nil, badRequest("this mock serve can't change the macOS proxy")
	}
	switch mode := s.Settings.Get().Mode; mode {
	case settings.ModeStandalone:
	case settings.ModeCharles:
		return nil, badRequest("in Charles mode Charles is the macOS proxy and forwards to mock; switch modes with `mock mode standalone`")
	default:
		return nil, badRequest("no mode is chosen yet: run `mock setup` in a terminal")
	}
	changed, err := s.SetMacOSProxy(*b.On)
	if s.Bus != nil {
		s.Bus.Publish("status", struct{}{}) // every dashboard shows the new state
	}
	if err != nil {
		return nil, badRequest("%v", err)
	}
	if changed == nil {
		changed = []string{}
	}
	return map[string]any{"on": *b.On, "changed": changed, "macos_proxy": s.MacOSProxy()}, nil
}

func (s *Server) flowPin(r *http.Request) (any, error) {
	var b struct {
		Pinned *bool `json:"pinned"`
	}
	if err := decode(r, &b); err != nil {
		return nil, err
	}
	if b.Pinned == nil {
		return nil, badRequest("send {\"pinned\": true} or {\"pinned\": false}")
	}
	sum, found, err := s.Flows.Pin(r.PathValue("id"), *b.Pinned)
	switch {
	case !found:
		return nil, fmt.Errorf("%w: flow %s is not in the log", errNotFound, r.PathValue("id"))
	case err != nil:
		return nil, badRequest("%v", err)
	}
	return sum, nil
}

func (s *Server) pendingEdit(r *http.Request) (any, error) {
	var e httpmsg.Edit
	if err := decode(r, &e); err != nil {
		return nil, err
	}
	d, err := s.Holds.Edit(r.PathValue("id"), &e)
	if err != nil && !errors.Is(err, hold.ErrNotFound) {
		return nil, badRequest("%v", err)
	}
	return d, err
}

func (s *Server) wait(r *http.Request) (any, error) {
	timeout := 120 * time.Second
	if v := r.URL.Query().Get("timeout"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			return nil, badRequest("timeout must be a duration like 90s or 5m")
		}
		timeout = min(d, 30*time.Minute)
	}
	d, err := s.Holds.Wait(r.Context(), timeout, r.URL.Query().Get("rule"))
	if d == nil || err != nil {
		return nil, err // nil, nil becomes 204 No Content
	}
	return d, nil
}

func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	fl, canFlush := w.(http.Flusher)
	if !canFlush {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	if !s.tokenOK(r) { // signed in with a session cookie: a dashboard, not the CLI
		s.dashboards.Add(1)
		defer s.dashboards.Add(-1)
	}
	ch, cancel := s.Bus.Subscribe(512)
	defer cancel()
	io.WriteString(w, ": connected\n\n")
	fl.Flush()
	ping := time.NewTicker(15 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case ev := <-ch:
			data, err := json.Marshal(ev.Data)
			if err != nil {
				continue
			}
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.Type, data)
			fl.Flush()
		case <-ping.C:
			io.WriteString(w, ": ping\n\n")
			fl.Flush()
		}
	}
}
