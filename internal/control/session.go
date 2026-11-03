package control

import (
	"bytes"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"sync"
	"time"
)

// How the dashboard logs in without the API token ever appearing in a page:
// `mock open` (which can read the token file) asks for a one-time code and
// opens /login?code=…; the server swaps the code for an HttpOnly,
// SameSite=Strict session cookie. Other local users and processes, which
// cannot read the token file, get nothing from the dashboard URL.
const (
	codeTTL    = time.Minute
	sessionTTL = 12 * time.Hour
	// csrfHeader must accompany cookie-authenticated API calls. Cross-site
	// pages cannot send custom headers without a CORS preflight, which this
	// server never approves.
	csrfHeader = "X-Mockctl-Csrf"
)

type sessions struct {
	mu    sync.Mutex
	codes map[string]time.Time
	ids   map[string]time.Time
}

func newSessions() *sessions {
	return &sessions{codes: map[string]time.Time{}, ids: map[string]time.Time{}}
}

func randomID() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

func (s *sessions) newCode() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prune()
	c := randomID()
	s.codes[c] = time.Now().Add(codeTTL)
	return c
}

// redeem consumes a one-time code and returns a new session id.
func (s *sessions) redeem(code string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prune()
	if _, ok := s.codes[code]; !ok {
		return "", false
	}
	delete(s.codes, code)
	id := randomID()
	s.ids[id] = time.Now().Add(sessionTTL)
	return id, true
}

func (s *sessions) valid(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	exp, ok := s.ids[id]
	return ok && time.Now().Before(exp)
}

func (s *sessions) prune() {
	now := time.Now()
	for k, exp := range s.codes {
		if now.After(exp) {
			delete(s.codes, k)
		}
	}
	for k, exp := range s.ids {
		if now.After(exp) {
			delete(s.ids, k)
		}
	}
}

// cookieName includes the port: browsers share cookies across ports.
func (s *Server) cookieName() string {
	_, port, _ := net.SplitHostPort(s.ControlAddr)
	return "mockctl_session_" + port
}

func (s *Server) tokenOK(r *http.Request) bool {
	tok := r.Header.Get("X-Mock-Token")
	return tok != "" && subtle.ConstantTimeCompare([]byte(tok), []byte(s.Token)) == 1
}

func (s *Server) sessionOK(r *http.Request) bool {
	c, err := r.Cookie(s.cookieName())
	return err == nil && s.sess.valid(c.Value)
}

// requireAuth accepts the API token (CLI) or a dashboard session cookie plus
// the CSRF header. EventSource cannot set headers, so the read-only event
// stream accepts the cookie alone (SameSite=Strict keeps it same-site).
func (s *Server) requireAuth(cookieAlone bool, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.tokenOK(r) || (s.sessionOK(r) && (cookieAlone || r.Header.Get(csrfHeader) == "1")) {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		io.WriteString(w, `{"error":"not signed in: run `+"`mock open`"+` (CLI calls need X-Mock-Token)"}`)
	})
}

// loginCode is called by `mock open` with the API token.
func (s *Server) loginCode(*http.Request) (any, error) {
	return map[string]string{"url": "/login?code=" + s.sess.newCode()}, nil
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	id, ok := s.sess.redeem(r.URL.Query().Get("code"))
	if !ok {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusForbidden)
		io.WriteString(w, lockedPage("This sign-in link has expired or was already used."))
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: s.cookieName(), Value: id, Path: "/", HttpOnly: true,
		SameSite: http.SameSiteStrictMode, MaxAge: int(sessionTTL / time.Second),
	})
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func lockedPage(msg string) string {
	return fmt.Sprintf(`<!doctype html><meta charset="utf-8"><title>mockctl</title><link rel="icon" href="data:,">
<p>%s</p><p>Open the dashboard from a terminal with <code>mock open</code>.</p>`, msg)
}

// basePolicy is the Content-Security-Policy of every response: scripts, styles
// and connections from this server only, no framing.
const basePolicy = "default-src 'self'; img-src 'self' data:; frame-ancestors 'none'; base-uri 'none'; form-action 'self'"

// pagePolicy is the dashboard page's policy. It also allows <style> elements
// that carry this page's nonce: the body editor (CodeMirror) adds its layout
// styles that way. Other inline styles stay blocked.
func pagePolicy(nonce string) string {
	return basePolicy + "; style-src 'self' 'nonce-" + nonce + "'"
}

// newNonce returns a fresh CSP nonce: one per page load.
func newNonce() string {
	b := make([]byte, 18)
	rand.Read(b)
	return base64.StdEncoding.EncodeToString(b)
}

// withNonce hands the page its nonce in a <meta name="csp-nonce"> tag.
func withNonce(page []byte, nonce string) []byte {
	meta := []byte(`<meta name="csp-nonce" content="` + nonce + `">`)
	if i := bytes.Index(page, []byte("</head>")); i >= 0 {
		return slices.Concat(page[:i], meta, page[i:])
	}
	return slices.Concat(meta, page)
}

// securityHeaders stop the dashboard being framed (clickjacking), restrict
// what it may load, and turn off MIME sniffing.
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Frame-Options", "DENY")
		h.Set("Content-Security-Policy", basePolicy)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}
