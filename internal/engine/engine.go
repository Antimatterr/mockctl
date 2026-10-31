// Package engine is the proxy: it decides which connections to decrypt, runs
// the matching mocks on each request and response, and records the traffic.
package engine

import (
	"bytes"
	"container/list"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/elazarl/goproxy"
	"golang.org/x/net/publicsuffix"

	"github.com/Antimatterr/mockctl/internal/actions"
	"github.com/Antimatterr/mockctl/internal/flowlog"
	"github.com/Antimatterr/mockctl/internal/hold"
	"github.com/Antimatterr/mockctl/internal/httpmsg"
	"github.com/Antimatterr/mockctl/internal/rules"
)

// Bodies larger than this are passed through untouched instead of being
// buffered for editing.
const maxEditBody = 32 << 20

type Config struct {
	// CA signs the certificates presented for decrypted hosts.
	CA tls.Certificate
	// Upstream is an optional proxy URL that all outgoing traffic goes
	// through (the mock → Charles chain).
	Upstream string
	// UpstreamInsecure skips TLS verification of real servers.
	UpstreamInsecure bool
	// PauseTimeout auto-releases held flows.
	PauseTimeout time.Duration
	Logf         func(format string, args ...any)
	// Verbose also logs goproxy's per-connection messages. They name every
	// host the machine connects to, so they are off by default.
	Verbose bool
	// BlockedPorts are loopback ports the proxy must never connect to: mock's
	// own control and proxy ports.
	BlockedPorts []int
	// OnRefused is called when a client refuses mock's certificate.
	OnRefused func()
}

type Engine struct {
	cfg       Config
	blocked   map[string]bool
	dialer    *net.Dialer
	rules     *rules.Holder
	holds     *hold.Registry
	flows     *flowlog.Log
	proxy     *goproxy.ProxyHttpServer
	transport *http.Transport
	mitm      *goproxy.ConnectAction
	watch     atomic.Pointer[[]watchGlob]

	refusedMu sync.Mutex
	refused   map[string]*Refusal
	certs     *certStore

	keepCredentials atomic.Bool
}

// SetKeepCredentials says whether the traffic log keeps cookie and
// authorization values. Off (the default), they are hidden as traffic is
// captured, so nothing that reads the log later, through the API or
// dashboard, can get them; turning it on affects new traffic only.
func (e *Engine) SetKeepCredentials(on bool) { e.keepCredentials.Store(on) }

// forLog is s as the traffic log keeps it.
func (e *Engine) forLog(s *httpmsg.Snap) *httpmsg.Snap {
	if e.keepCredentials.Load() {
		return s
	}
	return s.WithoutCredentials()
}

// Refusal records clients refusing mock's certificate for a host: apps that
// pin their server's certificate (VPN clients, some sign-in flows) never
// accept a substitute, trusted or not.
type Refusal struct {
	Host          string    `json:"host"`
	Count         int       `json:"count"`
	Reason        string    `json:"reason"`
	Last          time.Time `json:"last"`
	PassedThrough bool      `json:"passed_through"` // no longer decrypted, until mock restarts
}

const (
	passAfterRefusals = 2 // within refusalWindow, before a watched host is passed through
	refusalWindow     = 10 * time.Minute
)

func New(cfg Config, rs *rules.Holder, holds *hold.Registry, flows *flowlog.Log) (*Engine, error) {
	if cfg.PauseTimeout <= 0 {
		cfg.PauseTimeout = 5 * time.Minute
	}
	if cfg.Logf == nil {
		cfg.Logf = func(string, ...any) {}
	}
	var upstream *url.URL
	if cfg.Upstream != "" {
		u, err := url.Parse(cfg.Upstream)
		if err != nil || u.Host == "" {
			return nil, fmt.Errorf("upstream %q is not a proxy URL like http://127.0.0.1:8888", cfg.Upstream)
		}
		upstream = u
	}
	e := &Engine{cfg: cfg, rules: rs, holds: holds, flows: flows, blocked: map[string]bool{}, refused: map[string]*Refusal{},
		dialer: &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}}
	for _, p := range cfg.BlockedPorts {
		e.blocked[strconv.Itoa(p)] = true
	}
	e.transport = newTransport(upstream, cfg.UpstreamInsecure, e.dial)

	p := goproxy.NewProxyHttpServer()
	// goproxy reports a client refusing mock's certificate only as a log line,
	// so every line is checked for that, even when not shown.
	p.Logger = logfLogger(func(format string, args ...any) {
		msg := fmt.Sprintf(format, args...)
		if m := handshakeFailed.FindStringSubmatch(msg); m != nil {
			e.clientRefused(m[1], m[2])
		}
		if cfg.Verbose {
			cfg.Logf("%s", msg)
		}
	})
	p.Tr = e.transport
	// Dial real servers directly; never pick up HTTPS_PROXY from the
	// environment, which could point back at Charles and loop.
	p.ConnectDial = nil
	if upstream != nil {
		p.ConnectDial = p.NewConnectDialToProxy(cfg.Upstream)
	}
	e.certs = newCertStore(1000)
	p.NonproxyHandler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "This is the mockctl proxy port. The dashboard is on the control port (see `mock status`).", http.StatusBadRequest)
	})
	e.mitm = &goproxy.ConnectAction{Action: goproxy.ConnectMitm, TLSConfig: e.siteTLSConfig}
	p.OnRequest().HandleConnectFunc(e.onConnect)
	p.OnRequest().DoFunc(e.onRequest)
	p.OnResponse().DoFunc(e.onResponse)
	e.proxy = p
	return e, nil
}

// plainKey marks requests that net/http hands to the proxy directly, i.e. not
// CONNECT tunnels. goproxy reads the requests inside a decrypted tunnel itself,
// with a fresh context, so they never carry it.
type plainKey struct{}

func (e *Engine) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			r = r.WithContext(context.WithValue(r.Context(), plainKey{}, true))
		}
		e.proxy.ServeHTTP(w, r)
	})
}

func newTransport(upstream *url.URL, insecure bool, dial func(context.Context, string, string) (net.Conn, error)) *http.Transport {
	t := &http.Transport{
		DialContext:           dial,
		TLSClientConfig:       &tls.Config{InsecureSkipVerify: insecure},
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: time.Second,
	}
	if upstream != nil {
		t.Proxy = http.ProxyURL(upstream)
	}
	return t
}

type logfLogger func(string, ...any)

func (l logfLogger) Printf(format string, v ...any) { l(strings.TrimSuffix(format, "\n"), v...) }

var errBlocked = errors.New("mockctl: refusing to connect to its own control or proxy port")

// dial connects to real servers (and tunnel targets). It refuses mock's own
// loopback ports, so nothing can reach the control API through the proxy,
// and it connects to the address it checked rather than resolving twice.
func (e *Engine) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || !e.blocked[port] {
		return e.dialer.DialContext(ctx, network, addr)
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	if loopbackAmong(ips) {
		return nil, errBlocked
	}
	var lastErr error
	for _, ip := range ips {
		c, err := e.dialer.DialContext(ctx, network, net.JoinHostPort(ip.IP.String(), port))
		if err == nil {
			return c, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

// blockedTarget reports whether host:port is one of mock's own loopback ports.
func (e *Engine) blockedTarget(ctx context.Context, host, port string) bool {
	if !e.blocked[port] {
		return false
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	return err == nil && loopbackAmong(ips)
}

func loopbackAmong(ips []net.IPAddr) bool {
	for _, ip := range ips {
		if ip.IP.IsLoopback() || ip.IP.IsUnspecified() {
			return true
		}
	}
	return false
}

// certStore caches the certificates minted for decrypted hosts. It is
// bounded, and keys are generated outside the lock (once per host).
type certStore struct {
	mu       sync.Mutex
	max      int
	order    *list.List // front = most recently used host
	m        map[string]*list.Element
	inflight map[string]*certCall
}

type certEntry struct {
	host string
	cert *tls.Certificate
}

type certCall struct {
	done chan struct{}
	cert *tls.Certificate
	err  error
}

func newCertStore(max int) *certStore {
	return &certStore{max: max, order: list.New(), m: map[string]*list.Element{}, inflight: map[string]*certCall{}}
}

func (s *certStore) Fetch(host string, gen func() (*tls.Certificate, error)) (*tls.Certificate, error) {
	s.mu.Lock()
	if el := s.m[host]; el != nil {
		s.order.MoveToFront(el)
		c := el.Value.(*certEntry).cert
		s.mu.Unlock()
		return c, nil
	}
	if call := s.inflight[host]; call != nil {
		s.mu.Unlock()
		<-call.done
		return call.cert, call.err
	}
	call := &certCall{done: make(chan struct{})}
	s.inflight[host] = call
	s.mu.Unlock()

	call.cert, call.err = gen()

	s.mu.Lock()
	delete(s.inflight, host)
	if call.err == nil {
		s.m[host] = s.order.PushFront(&certEntry{host, call.cert})
		for s.order.Len() > s.max {
			oldest := s.order.Back()
			s.order.Remove(oldest)
			delete(s.m, oldest.Value.(*certEntry).host)
		}
	}
	s.mu.Unlock()
	close(call.done)
	return call.cert, call.err
}

// siteTLSConfig is what mock shows a client for a decrypted host: a
// certificate for that host, signed by mock's CA. mock signs these itself,
// rather than through goproxy, because goproxy needs the CA key's bytes and
// the key may be in the Keychain, where it can only be asked to sign.
func (e *Engine) siteTLSConfig(host string, _ *goproxy.ProxyCtx) (*tls.Config, error) {
	name := host
	if h, _, err := net.SplitHostPort(host); err == nil {
		name = h
	}
	cert, err := e.certs.Fetch(name, func() (*tls.Certificate, error) { return signSite(e.cfg.CA, name) })
	if err != nil {
		e.cfg.Logf("%s: can't sign a certificate for it: %v", name, err)
		return nil, err
	}
	return &tls.Config{InsecureSkipVerify: true, Certificates: []tls.Certificate{*cert}}, nil
}

// signSite makes a certificate for one host, with a fresh key, signed by the
// CA through crypto.Signer (a file key or a Keychain key alike).
func signSite(ca tls.Certificate, host string) (*tls.Certificate, error) {
	signer, ok := ca.PrivateKey.(crypto.Signer)
	if !ok {
		return nil, fmt.Errorf("the CA key can't sign (%T)", ca.PrivateKey)
	}
	caCert := ca.Leaf
	if caCert == nil {
		var err error
		if caCert, err = x509.ParseCertificate(ca.Certificate[0]); err != nil {
			return nil, err
		}
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return nil, err
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: host, Organization: []string{"mockctl"}},
		NotBefore:             now.Add(-24 * time.Hour),
		NotAfter:              now.Add(365 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	if tmpl.NotAfter.After(caCert.NotAfter) {
		tmpl.NotAfter = caCert.NotAfter // a site certificate can't outlive its CA
	}
	if ip := net.ParseIP(host); ip != nil {
		tmpl.IPAddresses = []net.IP{ip}
	} else {
		tmpl.DNSNames = []string{host}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, caCert, key.Public(), signer)
	if err != nil {
		return nil, err
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	return &tls.Certificate{Certificate: [][]byte{der, ca.Certificate[0]}, PrivateKey: key, Leaf: leaf}, nil
}

// intercepts decides whether traffic for host is decrypted and inspected.
// Everything else is tunneled byte-for-byte, so apps with pinned
// certificates are never affected.
func (e *Engine) intercepts(host string) bool {
	return e.rules.Load().InterceptsHost(host) || e.watched(host)
}

type watchGlob struct {
	src  string
	glob *rules.Glob
}

// SetWatch sets the hosts that are always decrypted and logged, even when no
// mock targets them, so their traffic shows up in the dashboard.
func (e *Engine) SetWatch(patterns []string) error {
	list := make([]watchGlob, 0, len(patterns))
	for _, p := range patterns {
		if p = strings.TrimSpace(p); p == "" {
			continue
		}
		g, err := rules.NewHostGlob(p)
		if err != nil {
			return fmt.Errorf("watch host %q: %v", p, err)
		}
		list = append(list, watchGlob{p, g})
	}
	e.watch.Store(&list)
	return nil
}

func (e *Engine) Watching() []string {
	out := []string{}
	if l := e.watch.Load(); l != nil {
		for _, w := range *l {
			out = append(out, w.src)
		}
	}
	return out
}

func (e *Engine) watched(host string) bool {
	if l := e.watch.Load(); l != nil {
		host = strings.ToLower(host)
		for _, w := range *l {
			if w.glob.Match(host) {
				return true
			}
		}
	}
	return false
}

func (e *Engine) onConnect(host string, ctx *goproxy.ProxyCtx) (*goproxy.ConnectAction, string) {
	h := host
	if hh, port, err := net.SplitHostPort(host); err == nil {
		h = hh
		if e.blockedTarget(ctx.Req.Context(), hh, port) {
			return goproxy.RejectConnect, host
		}
	}
	if e.rules.Load().InterceptsHost(h) || (e.watched(h) && !e.passedThrough(h)) {
		return e.mitm, host
	}
	return goproxy.OkConnect, host
}

var handshakeFailed = regexp.MustCompile(`Cannot handshake client (\S+) (.*)$`)

// clientRefused records a client refusing mock's certificate for hostport.
// A merely watched host is passed through untouched once that repeats, so
// apps that pin their server's certificate keep working; a host with a mock
// stays decrypted (the user asked for it), and the refusal is reported.
func (e *Engine) clientRefused(hostport, reason string) {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	host = strings.ToLower(host)
	mocked := e.rules.Load().InterceptsHost(host)
	e.refusedMu.Lock()
	r := e.refused[host]
	if r == nil {
		r = &Refusal{Host: host}
		e.refused[host] = r
	}
	if time.Since(r.Last) > refusalWindow && !r.PassedThrough {
		r.Count = 0
	}
	r.Count++
	r.Last, r.Reason = time.Now(), reason
	startPass := !mocked && !r.PassedThrough && r.Count >= passAfterRefusals
	if startPass {
		r.PassedThrough = true
	}
	first := r.Count == 1
	e.refusedMu.Unlock()

	switch {
	case startPass:
		e.cfg.Logf("%s: a client refused mock's certificate again (%s), so this host is now passed through untouched (an app that pins its certificate, like a VPN client?). `mock restart` decrypts it again", host, reason)
	case first && mocked:
		e.cfg.Logf("%s: a client refused mock's certificate (%s). The host has a mock, so it stays decrypted; switch the mock off if that client must work", host, reason)
	case first:
		e.cfg.Logf("%s: a client refused mock's certificate (%s); if it happens again, the host is passed through untouched", host, reason)
	}
	if (first || startPass) && e.cfg.OnRefused != nil {
		e.cfg.OnRefused()
	}
}

func (e *Engine) passedThrough(host string) bool {
	e.refusedMu.Lock()
	defer e.refusedMu.Unlock()
	r := e.refused[strings.ToLower(host)]
	return r != nil && r.PassedThrough
}

// Refused lists the hosts whose clients refused mock's certificate, newest first.
func (e *Engine) Refused() []Refusal {
	e.refusedMu.Lock()
	defer e.refusedMu.Unlock()
	list := make([]Refusal, 0, len(e.refused))
	for _, r := range e.refused {
		list = append(list, *r)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Last.After(list[j].Last) })
	return list
}

// flowState follows one request through the request and response handlers.
type flowState struct {
	flow    *flowlog.Flow
	applied []*rules.Rule
	reqSnap *httpmsg.Snap
	killed  bool
	plain   bool // served by net/http (see plainKey), not inside a tunnel
}

// dropPlain breaks the client connection of a killed plain-HTTP flow. goproxy
// replies to those through net/http, which would turn the kill into a tidy
// 500 or an empty 200; net/http instead closes the connection when a handler
// panics with ErrAbortHandler, and recovers that panic by design. Tunnels are
// served on goproxy's own goroutines, where a panic would crash the process,
// so this does nothing for them.
func dropPlain(st *flowState) {
	if st.plain {
		panic(http.ErrAbortHandler)
	}
}

func (e *Engine) note(st *flowState, msg string) {
	e.flows.Update(st.flow, func(f *flowlog.Flow) { f.AddError(msg) })
	e.cfg.Logf("%s: %s", st.flow.ID, msg)
}

func (e *Engine) onRequest(req *http.Request, ctx *goproxy.ProxyCtx) (*http.Request, *http.Response) {
	host := req.URL.Hostname()
	set := e.rules.Load()
	if !set.InterceptsHost(host) && !e.watched(host) {
		return req, nil // plain-HTTP request for a host nobody asked about
	}
	st := &flowState{plain: req.Context().Value(plainKey{}) != nil}
	ctx.UserData = st
	ctx.RoundTripper = goproxy.RoundTripperFunc(e.roundTrip)
	st.flow = e.flows.Begin(req)

	body, complete, err := readRequestBody(req)
	if err != nil {
		e.note(st, "reading request body: "+err.Error())
	}

	// A CORS preflight is only acted on by mocks for OPTIONS itself;
	// otherwise a mock for the real call would break the browser's preflight.
	preflight := req.Method == http.MethodOptions && req.Header.Get("Access-Control-Request-Method") != ""
	var responder *rules.Rule
	for _, r := range set.Rules() {
		if (preflight && r.Method != http.MethodOptions) || !r.Matches(req) {
			continue
		}
		if r.Respond != nil && responder != nil {
			continue // the first response mock answers
		}
		e.rules.Hits.Hit(r.Key)
		st.applied = append(st.applied, r)
		if r.Respond != nil {
			responder = r
		}
	}
	if len(st.applied) > 0 {
		keys := make([]string, len(st.applied))
		for i, r := range st.applied {
			keys[i] = r.Key
		}
		e.flows.Update(st.flow, func(f *flowlog.Flow) { f.Rules = keys })
	}

	orig := httpmsg.RequestSnap(req, body)
	changed := false
	for _, r := range st.applied {
		if r.Rewrite == nil {
			continue
		}
		nb := actions.RewriteRequest(req, body, r.Rewrite)
		if r.Rewrite.Body != nil && !complete {
			e.note(st, fmt.Sprintf("%s: request body is over %d MiB; body not replaced", r.Key, maxEditBody>>20))
		} else {
			body = nb
		}
		changed = true
	}
	if changed {
		e.flows.Update(st.flow, func(f *flowlog.Flow) { f.AddAction("REWRITE_REQ") })
	}

	if r := first(st.applied, (*rules.Rule).PausesRequest); r != nil {
		final, out, edited := e.hold(st, hold.Request, r, httpmsg.RequestSnap(req, body), nil, req)
		if out == hold.Killed || out == hold.ClientGone {
			st.killed = true
			reqSnap := e.forLog(httpmsg.RequestSnap(req, body).Capped())
			e.flows.Finish(st.flow, func(f *flowlog.Flow) { f.Request = reqSnap })
			return req, nil // roundTrip sees st.killed and drops the connection
		}
		if edited {
			if err := applyRequestSnap(req, final); err != nil {
				e.note(st, "edit not applied: "+err.Error())
			} else {
				body, complete, changed = final.Body, true, true
			}
		}
	}
	if changed && complete {
		actions.SetRequestBody(req, body)
	}

	var resp *http.Response
	if responder != nil {
		resp = actions.BuildResponse(req, responder.Respond)
		resp.Header.Set("X-Mockctl-Rule", responder.Key)
		addCORS(req, resp)
		e.flows.Update(st.flow, func(f *flowlog.Flow) { f.AddAction("MOCK") })
	}

	st.reqSnap = httpmsg.RequestSnap(req, body)
	reqLog, origLog := e.forLog(st.reqSnap.Capped()), e.forLog(orig.Capped())
	e.flows.Update(st.flow, func(f *flowlog.Flow) {
		f.Method, f.URL, f.Host, f.Path = req.Method, req.URL.String(), req.URL.Hostname(), req.URL.Path
		f.Request = reqLog
		if changed {
			f.OrigRequest = origLog
		}
	})
	return req, resp
}

func (e *Engine) hold(st *flowState, phase hold.Phase, r *rules.Rule, msg, reqCtx *httpmsg.Snap, req *http.Request) (*httpmsg.Snap, hold.Outcome, bool) {
	e.flows.Update(st.flow, func(f *flowlog.Flow) { f.AddAction("HELD"); f.State = "held" })
	final, out, edited := e.holds.Hold(req.Context(), st.flow.ID, phase, r.Key, msg, reqCtx, e.cfg.PauseTimeout)
	e.flows.Update(st.flow, func(f *flowlog.Flow) {
		f.State = "active"
		if edited {
			f.AddAction("EDITED")
		}
		switch out {
		case hold.Killed:
			f.AddAction("KILLED")
		case hold.Auto:
			f.AddAction("AUTO_RELEASED")
		case hold.ClientGone:
			f.AddError("client disconnected while held")
		}
	})
	return final, out, edited
}

var errKilled = errors.New("mockctl: flow killed")

func (e *Engine) roundTrip(req *http.Request, ctx *goproxy.ProxyCtx) (*http.Response, error) {
	st, _ := ctx.UserData.(*flowState)
	if st != nil && st.killed {
		return nil, errKilled
	}
	resp, err := e.transport.RoundTrip(req)
	if err != nil {
		if st != nil {
			e.flows.Update(st.flow, func(f *flowlog.Flow) { f.AddAction("ERROR"); f.AddError(err.Error()) })
		}
		// A readable 502 is easier to debug than a dropped connection.
		return errorResponse(req, http.StatusBadGateway, "mockctl: upstream error: "+err.Error()), nil
	}
	return resp, nil
}

func (e *Engine) onResponse(resp *http.Response, ctx *goproxy.ProxyCtx) *http.Response {
	st, _ := ctx.UserData.(*flowState)
	if st == nil {
		return resp
	}
	if resp == nil { // plain-HTTP flow whose round trip failed or was killed
		e.flows.Finish(st.flow, func(f *flowlog.Flow) {
			if ctx.Error != nil && !st.killed {
				f.AddError(ctx.Error.Error())
			}
		})
		if st.killed {
			dropPlain(st)
		}
		return nil
	}
	// A protocol switch (WebSocket) hands goproxy the raw connection as the
	// body; wrapping or reading it would break the upgrade.
	if resp.StatusCode == http.StatusSwitchingProtocols {
		status := resp.StatusCode
		e.flows.Finish(st.flow, func(f *flowlog.Flow) { f.Status = status })
		return resp
	}
	pauser := first(st.applied, (*rules.Rule).PausesResponse)
	if pauser == nil {
		e.logStreaming(st, resp)
		return resp
	}
	// An event stream never ends, so it cannot be buffered for editing.
	if strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		e.note(st, "event stream passed through without pausing (it cannot be held)")
		e.logStreaming(st, resp)
		return resp
	}
	body, err := readResponseBody(resp)
	if err != nil {
		e.note(st, "response passed through without pausing: "+err.Error())
		e.logStreaming(st, resp)
		return resp
	}
	orig := httpmsg.ResponseSnap(resp, body)
	final, out, edited := e.hold(st, hold.Response, pauser, orig, st.reqSnap, ctx.Req)
	if out == hold.Killed {
		status := resp.StatusCode
		e.flows.Finish(st.flow, func(f *flowlog.Flow) { f.Status = status })
		dropPlain(st)
		// In a tunnel the client gets the status line, then the connection breaks.
		resp.Body = io.NopCloser(failingReader{})
		resp.ContentLength = -1
		resp.Header.Del("Content-Length")
		return resp
	}
	if edited {
		actions.SetStatus(resp, final.Status)
		resp.Header = final.Header.Clone()
		body = final.Body
	}
	actions.SetResponseBody(resp, body)
	snap := e.forLog(httpmsg.ResponseSnap(resp, body).Capped())
	origLog := e.forLog(orig.Capped())
	e.flows.Finish(st.flow, func(f *flowlog.Flow) {
		f.Status, f.ContentType, f.Response = snap.Status, snap.Header.Get("Content-Type"), snap
		if edited {
			f.OrigResponse = origLog
		}
	})
	return resp
}

// logStreaming records the response without buffering it, so long-polling and
// streaming responses keep flowing to the client.
func (e *Engine) logStreaming(st *flowState, resp *http.Response) {
	status, ctype := resp.StatusCode, resp.Header.Get("Content-Type")
	e.flows.Update(st.flow, func(f *flowlog.Flow) { f.Status, f.ContentType = status, ctype })
	if resp.Body == nil || resp.Body == http.NoBody {
		snap := e.forLog(httpmsg.ResponseSnap(resp, nil))
		e.flows.Finish(st.flow, func(f *flowlog.Flow) { f.Response = snap })
		return
	}
	// Watched hosts carry lots of static assets; only API-like and text bodies are kept.
	kind := bodyLogFor(ctype)
	limit := httpmsg.MaxLogBody
	if kind == logNoBody {
		limit = 0
	}
	flowlog.Tee(resp, limit, func(snap *httpmsg.Snap, err error) {
		if kind == logIfText && snap != nil && !looksLikeText(snap.Body) {
			snap.Body, snap.Truncated, snap.Encoding = nil, false, ""
		}
		snap = e.forLog(snap)
		e.flows.Finish(st.flow, func(f *flowlog.Flow) {
			f.Response = snap
			if err != nil {
				f.AddError("response body: " + err.Error())
			}
		})
	})
}

// bodyLog says whether the traffic log keeps a response body (which is also
// what the dashboard offers to turn into a mock).
type bodyLog int

const (
	logNoBody bodyLog = iota // static assets and media: watched hosts serve many
	logBody                  // API content: JSON, XML, text, forms
	logIfText                // any other type: kept if it turns out to be text
)

func bodyLogFor(contentType string) bodyLog {
	ct := strings.ToLower(contentType)
	switch {
	case strings.Contains(ct, "javascript"), strings.Contains(ct, "text/css"),
		strings.HasPrefix(ct, "image/"), strings.HasPrefix(ct, "font/"), strings.HasPrefix(ct, "audio/"), strings.HasPrefix(ct, "video/"),
		strings.Contains(ct, "octet-stream"), strings.Contains(ct, "zip"), strings.Contains(ct, "pdf"), strings.Contains(ct, "wasm"):
		return logNoBody
	case ct == "", strings.Contains(ct, "json"), strings.Contains(ct, "xml"), strings.HasPrefix(ct, "text/"),
		strings.Contains(ct, "x-www-form-urlencoded"):
		return logBody
	}
	return logIfText
}

// looksLikeText reports whether b is readable text: UTF-8 without NUL bytes.
// A body cut at the size limit may end inside a character, which is allowed.
func looksLikeText(b []byte) bool {
	if bytes.IndexByte(b, 0) >= 0 {
		return false
	}
	for i := 0; i < utf8.UTFMax && len(b) > 0 && !utf8.Valid(b); i++ {
		b = b[:len(b)-1]
	}
	return utf8.Valid(b)
}

// readRequestBody buffers the request body (up to maxEditBody) and puts a
// replay reader back on req. complete is false when the body was larger.
func readRequestBody(req *http.Request) (body []byte, complete bool, err error) {
	if req.Body == nil || req.Body == http.NoBody {
		return nil, true, nil
	}
	orig := req.Body
	buf, err := io.ReadAll(io.LimitReader(orig, maxEditBody+1))
	if err != nil || len(buf) > maxEditBody {
		req.Body = readCloser{io.MultiReader(bytes.NewReader(buf), orig), orig}
		return buf, false, err
	}
	req.Body = io.NopCloser(bytes.NewReader(buf))
	return buf, true, nil
}

// readResponseBody buffers and decodes the whole response body. On success the
// response carries the decoded body; on failure it is left streamable.
func readResponseBody(resp *http.Response) ([]byte, error) {
	if resp.Body == nil || resp.Body == http.NoBody {
		return nil, nil
	}
	orig := resp.Body
	raw, err := io.ReadAll(io.LimitReader(orig, maxEditBody+1))
	if err != nil || len(raw) > maxEditBody {
		resp.Body = readCloser{io.MultiReader(bytes.NewReader(raw), orig), orig}
		if err == nil {
			err = fmt.Errorf("body is over %d MiB", maxEditBody>>20)
		}
		return nil, err
	}
	orig.Close()
	body := raw
	if enc := resp.Header.Get("Content-Encoding"); enc != "" {
		if body, err = actions.Decode(raw, enc, maxEditBody); err != nil {
			resp.Body = io.NopCloser(bytes.NewReader(raw))
			return nil, err
		}
	}
	actions.SetResponseBody(resp, body)
	return body, nil
}

func applyRequestSnap(req *http.Request, s *httpmsg.Snap) error {
	if s.URL != req.URL.String() {
		if err := actions.SetRequestURL(req, s.URL); err != nil {
			return err
		}
	}
	req.Method = s.Method
	req.Header = s.Header.Clone()
	actions.SetRequestBody(req, s.Body)
	return nil
}

func errorResponse(req *http.Request, status int, msg string) *http.Response {
	h := http.Header{}
	h.Set("Content-Type", "text/plain; charset=utf-8")
	h.Set("X-Mockctl-Error", "1")
	return actions.NewResponse(req, status, h, []byte(msg+"\n"))
}

// addCORS lets a page on the same site (e.g. app.example.com calling
// api.example.com) read a mocked response, as the real server would.
// Other websites are never let in; a mock can still set its own CORS headers.
func addCORS(req *http.Request, resp *http.Response) {
	origin := req.Header.Get("Origin")
	if origin == "" || resp.Header.Get("Access-Control-Allow-Origin") != "" {
		return
	}
	u, err := url.Parse(origin)
	if err != nil || strings.EqualFold(u.Host, req.URL.Host) || !sameSite(u.Hostname(), req.URL.Hostname()) {
		return
	}
	resp.Header.Set("Access-Control-Allow-Origin", origin)
	resp.Header.Set("Access-Control-Allow-Credentials", "true")
	resp.Header.Add("Vary", "Origin")
}

func sameSite(a, b string) bool {
	sa, err1 := publicsuffix.EffectiveTLDPlusOne(strings.ToLower(a))
	sb, err2 := publicsuffix.EffectiveTLDPlusOne(strings.ToLower(b))
	return err1 == nil && err2 == nil && sa == sb
}

func first(list []*rules.Rule, pred func(*rules.Rule) bool) *rules.Rule {
	for _, r := range list {
		if pred(r) {
			return r
		}
	}
	return nil
}

type readCloser struct {
	io.Reader
	io.Closer
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errKilled }
