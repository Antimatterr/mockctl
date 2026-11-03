package control

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/Antimatterr/mockctl/internal/engine"
	"github.com/Antimatterr/mockctl/internal/events"
	"github.com/Antimatterr/mockctl/internal/flowlog"
	"github.com/Antimatterr/mockctl/internal/hold"
	"github.com/Antimatterr/mockctl/internal/plumbing"
	"github.com/Antimatterr/mockctl/internal/rules"
	"github.com/Antimatterr/mockctl/internal/settings"
	"github.com/Antimatterr/mockctl/internal/uimocks"
)

const testToken = "test-token-0123456789abcdef0123456789abcdef"

func newServer(t *testing.T) (http.Handler, string) {
	t.Helper()
	s := newTestServer(t, "127.0.0.1:8890")
	return s.Handler(), s.cookieName()
}

func newTestServer(t *testing.T, controlAddr string) *Server {
	t.Helper()
	dir := t.TempDir()
	bus := events.NewBus()
	rs := rules.NewHolder()
	mocks, err := uimocks.Open(filepath.Join(dir, "mocks.json"), rs, bus)
	if err != nil {
		t.Fatal(err)
	}
	cfg, _ := settings.Open(filepath.Join(dir, "config.json"))
	certPEM, keyPEM, _ := plumbing.GenerateCA("test CA")
	ca, _ := tls.X509KeyPair(certPEM, keyPEM)
	holds, flows := hold.New(bus), flowlog.New(bus)
	eng, err := engine.New(engine.Config{CA: ca}, rs, holds, flows)
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{
		Holds: holds, Flows: flows, Engine: eng, Mocks: mocks, Bus: bus, Settings: cfg,
		ApplyWatch: func() {}, CharlesHosts: func() []string { return nil },
		Web: fstest.MapFS{
			"index.html":         {Data: []byte("<!doctype html><html><head><title>dashboard</title></head><body></body></html>")},
			"assets/index-1a.js": {Data: []byte("console.log(1)")},
		},
		Token: testToken, ControlAddr: controlAddr,
	}
	return s
}

func req(h http.Handler, method, path string, header map[string]string, cookie *http.Cookie) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://127.0.0.1:8890"+path, nil)
	r.Host = "127.0.0.1:8890"
	for k, v := range header {
		r.Header.Set(k, v)
	}
	if cookie != nil {
		r.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestDashboardPageNeverContainsTheToken(t *testing.T) {
	h, _ := newServer(t)
	w := req(h, "GET", "/", nil, nil)
	if w.Code != http.StatusUnauthorized || strings.Contains(w.Body.String(), testToken) || !strings.Contains(w.Body.String(), "mock open") {
		t.Fatalf("GET / without a session: %d %q", w.Code, w.Body.String())
	}
}

func TestLoginFlow(t *testing.T) {
	h, name := newServer(t)
	if w := req(h, "POST", "/api/login-code", nil, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("login code without the token: %d", w.Code)
	}
	w := req(h, "POST", "/api/login-code", map[string]string{"X-Mock-Token": testToken}, nil)
	var out struct{ URL string }
	json.NewDecoder(w.Body).Decode(&out)
	if w.Code != 200 || !strings.HasPrefix(out.URL, "/login?code=") {
		t.Fatalf("login code: %d %+v", w.Code, out)
	}
	w = req(h, "GET", out.URL, nil, nil)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("redeeming the code: %d", w.Code)
	}
	var cookie *http.Cookie
	for _, c := range w.Result().Cookies() {
		if c.Name == name {
			cookie = c
		}
	}
	if cookie == nil || !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode {
		t.Fatalf("session cookie = %+v", cookie)
	}
	if w := req(h, "GET", out.URL, nil, nil); w.Code != http.StatusForbidden {
		t.Errorf("a code must work only once, got %d", w.Code)
	}
	if w := req(h, "GET", "/", nil, cookie); w.Code != 200 || !strings.Contains(w.Body.String(), "dashboard") {
		t.Errorf("dashboard with a session: %d", w.Code)
	}
	// Cookie alone is not enough for the API: the CSRF header must come too.
	if w := req(h, "GET", "/api/status", nil, cookie); w.Code != http.StatusUnauthorized {
		t.Errorf("API with cookie but no CSRF header: %d", w.Code)
	}
	if w := req(h, "GET", "/api/status", map[string]string{"X-Mockctl-Csrf": "1"}, cookie); w.Code != 200 {
		t.Errorf("API with cookie + CSRF header: %d %s", w.Code, w.Body.String())
	}
	// The event stream accepts the cookie alone (EventSource cannot set headers).
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	r := httptest.NewRequest("GET", "http://127.0.0.1:8890/api/events", nil).WithContext(ctx)
	r.Host = "127.0.0.1:8890"
	r.AddCookie(cookie)
	ew := httptest.NewRecorder()
	h.ServeHTTP(ew, r)
	if ew.Code != 200 || !strings.Contains(ew.Body.String(), "connected") {
		t.Errorf("event stream with cookie: %d %q", ew.Code, ew.Body.String())
	}
}

func TestAPIAuth(t *testing.T) {
	h, name := newServer(t)
	for _, c := range []struct {
		name   string
		header map[string]string
		cookie *http.Cookie
		want   int
	}{
		{"nothing", nil, nil, 401},
		{"wrong token", map[string]string{"X-Mock-Token": "nope"}, nil, 401},
		{"token", map[string]string{"X-Mock-Token": testToken}, nil, 200},
		{"forged cookie", map[string]string{"X-Mockctl-Csrf": "1"}, &http.Cookie{Name: name, Value: "forged"}, 401},
		{"token in query (no longer accepted)", nil, nil, 401},
	} {
		path := "/api/status"
		if strings.Contains(c.name, "query") {
			path += "?token=" + testToken
		}
		if w := req(h, "GET", path, c.header, c.cookie); w.Code != c.want {
			t.Errorf("%s: %d, want %d", c.name, w.Code, c.want)
		}
	}
	if w := req(h, "GET", "/api/events?token="+testToken, nil, nil); w.Code != 401 {
		t.Errorf("event stream with ?token=: %d, want 401", w.Code)
	}
}

func TestSecurityHeadersAndHostCheck(t *testing.T) {
	h, _ := newServer(t)
	w := req(h, "GET", "/", nil, nil)
	for k, want := range map[string]string{
		"X-Frame-Options": "DENY", "X-Content-Type-Options": "nosniff",
	} {
		if got := w.Header().Get(k); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
	if csp := w.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "frame-ancestors 'none'") || !strings.Contains(csp, "default-src 'self'") {
		t.Errorf("CSP = %q", csp)
	}
	r := httptest.NewRequest("GET", "http://evil.example:8890/", nil)
	r.Host = "evil.example:8890"
	rw := httptest.NewRecorder()
	h.ServeHTTP(rw, r)
	if rw.Code != http.StatusForbidden {
		t.Errorf("foreign Host: %d", rw.Code)
	}
	body, _ := io.ReadAll(rw.Body)
	if strings.Contains(string(body), testToken) {
		t.Error("token leaked")
	}
}

// Requests a web page other than the dashboard sent are refused, signed in or
// not; the CLI sends no Origin header.
func TestOriginCheck(t *testing.T) {
	h, _ := newServer(t)
	token := map[string]string{"X-Mock-Token": testToken}
	with := func(origin string) map[string]string {
		return map[string]string{"X-Mock-Token": testToken, "Origin": origin}
	}
	var code struct{ URL string }
	json.NewDecoder(req(h, "POST", "/api/login-code", token, nil).Body).Decode(&code)
	for _, c := range []struct {
		name   string
		method string
		path   string
		header map[string]string
		want   int
	}{
		{"CLI (no Origin)", "GET", "/api/status", token, 200},
		{"dashboard origin", "POST", "/api/pending/resume-all", with("http://127.0.0.1:8890"), 200},
		{"dashboard via localhost", "GET", "/api/status", with("http://localhost:8890"), 200},
		{"dashboard via [::1]", "GET", "/api/status", with("http://[::1]:8890"), 200},
		{"other site", "POST", "/api/pending/resume-all", with("https://evil.example"), 403},
		{"other local app (same site, other port)", "GET", "/api/events", with("http://127.0.0.1:5173"), 403},
		{"https instead of http", "GET", "/api/status", with("https://127.0.0.1:8890"), 403},
		{"opaque origin (sandboxed page, file://)", "GET", "/api/status", with("null"), 403},
		{"sign-in link fetched by another page", "GET", code.URL, map[string]string{"Origin": "https://evil.example"}, 403},
	} {
		// The event stream never ends by itself: bound every request.
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		r := httptest.NewRequest(c.method, "http://127.0.0.1:8890"+c.path, nil).WithContext(ctx)
		r.Host = "127.0.0.1:8890"
		for k, v := range c.header {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		cancel()
		if w.Code != c.want {
			t.Errorf("%s: %d, want %d", c.name, w.Code, c.want)
		}
	}
}

func TestAssets(t *testing.T) {
	h, _ := newServer(t)
	w := req(h, "GET", "/assets/index-1a.js", nil, nil)
	if w.Code != http.StatusOK || w.Body.String() != "console.log(1)" {
		t.Fatalf("asset: %d %q", w.Code, w.Body.String())
	}
	if cc := w.Header().Get("Cache-Control"); !strings.Contains(cc, "immutable") {
		t.Errorf("asset Cache-Control = %q, want immutable (names are content-hashed)", cc)
	}
	if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/javascript") {
		t.Errorf("asset Content-Type = %q", ct)
	}
	for _, path := range []string{"/assets/", "/assets/missing.js"} {
		if w := req(h, "GET", path, nil, nil); w.Code != http.StatusNotFound || w.Header().Get("Cache-Control") != "" {
			t.Errorf("GET %s: %d, Cache-Control %q; want a plain 404", path, w.Code, w.Header().Get("Cache-Control"))
		}
	}
}

// signIn does what `mock open` and the browser do, and returns the session cookie.
func signIn(t *testing.T, h http.Handler) *http.Cookie {
	t.Helper()
	w := req(h, "POST", "/api/login-code", map[string]string{"X-Mock-Token": testToken}, nil)
	var code struct{ URL string }
	if err := json.Unmarshal(w.Body.Bytes(), &code); err != nil || code.URL == "" {
		t.Fatalf("login code: %d %s", w.Code, w.Body.String())
	}
	login := req(h, "GET", code.URL, nil, nil)
	var session *http.Cookie
	for _, c := range login.Result().Cookies() {
		session = c
	}
	if session == nil {
		t.Fatalf("no session cookie after login: %d", login.Code)
	}
	return session
}

// The page may add <style> elements only with its own nonce (the body editor
// needs that); a new nonce per load, and every other response keeps the strict policy.
func TestDashboardStyleNonce(t *testing.T) {
	h, _ := newServer(t)
	session := signIn(t, h)
	nonceRe := regexp.MustCompile(`<meta name="csp-nonce" content="([A-Za-z0-9+/=]{24})"></head>`)
	var seen []string
	for range 2 {
		w := req(h, "GET", "/", nil, session)
		m := nonceRe.FindStringSubmatch(w.Body.String())
		if w.Code != http.StatusOK || m == nil {
			t.Fatalf("GET /: %d %q", w.Code, w.Body.String())
		}
		csp := w.Header().Get("Content-Security-Policy")
		if !strings.Contains(csp, "style-src 'self' 'nonce-"+m[1]+"'") || strings.Contains(csp, "unsafe-inline") || !strings.HasPrefix(csp, basePolicy) {
			t.Errorf("page CSP = %q, want the base policy plus style-src with nonce %s", csp, m[1])
		}
		seen = append(seen, m[1])
	}
	if seen[0] == seen[1] {
		t.Error("two page loads got the same nonce")
	}
	if csp := req(h, "GET", "/api/status", map[string]string{"X-Mock-Token": testToken}, nil).Header().Get("Content-Security-Policy"); csp != basePolicy {
		t.Errorf("API CSP = %q, want the base policy", csp)
	}
	if csp := req(h, "GET", "/", nil, nil).Header().Get("Content-Security-Policy"); csp != basePolicy {
		t.Errorf("signed-out page CSP = %q, want the base policy (no nonce)", csp)
	}
}

func TestDashboardNotBuilt(t *testing.T) {
	s := &Server{Web: fstest.MapFS{}, Token: testToken, ControlAddr: "127.0.0.1:8890"}
	h := s.Handler()
	session := signIn(t, h)
	if w := req(h, "GET", "/", nil, session); w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "make build") {
		t.Fatalf("GET / without a built dashboard: %d %q", w.Code, w.Body.String())
	}
}

// Every change made through the API is recorded with who made it: the
// dashboard, or the program behind the connection (here, this test).
func TestChangesRecordWhoMadeThem(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := newTestServer(t, ln.Addr().String())
	srv := httptest.NewUnstartedServer(s.Handler())
	srv.Listener.Close()
	srv.Listener = ln
	srv.Start()
	defer srv.Close()

	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	call := func(method, path, body string, header map[string]string, cookie *http.Cookie) *http.Response {
		t.Helper()
		req, _ := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
		for k, v := range header {
			req.Header.Set(k, v)
		}
		if cookie != nil {
			req.AddCookie(cookie)
		}
		resp, err := noRedirect.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { resp.Body.Close() })
		return resp
	}
	token := map[string]string{"X-Mock-Token": testToken, "Content-Type": "application/json"}
	if r := call("POST", "/api/mocks", `{"host":"api.example.com","path":"/api/items","label":"Items"}`, token, nil); r.StatusCode != 200 {
		t.Fatalf("add mock: %d", r.StatusCode)
	}
	if r := call("PUT", "/api/settings", `{"keep_credentials":true}`, token, nil); r.StatusCode != 200 {
		t.Fatalf("settings: %d", r.StatusCode)
	}
	if r := call("DELETE", "/api/flows", "", token, nil); r.StatusCode != 200 {
		t.Fatalf("clear traffic: %d", r.StatusCode)
	}
	call("GET", "/api/status", "", token, nil) // reading changes nothing

	// A change made from the dashboard: signed in with a one-time link.
	var code struct{ URL string }
	json.NewDecoder(call("POST", "/api/login-code", "", token, nil).Body).Decode(&code)
	var session *http.Cookie
	for _, c := range call("GET", code.URL, "", nil, nil).Cookies() {
		session = c
	}
	if session == nil {
		t.Fatal("no session cookie")
	}
	if r := call("PUT", "/api/settings", `{"watch":["api.example.com"]}`, map[string]string{"X-Mockctl-Csrf": "1"}, session); r.StatusCode != 200 {
		t.Fatalf("dashboard settings change: %d", r.StatusCode)
	}

	changes := s.Changes() // newest first
	if len(changes) != 5 {
		t.Fatalf("changes = %+v, want 5 (a GET is not a change)", changes)
	}
	me := fmt.Sprintf("(pid %d)", os.Getpid())
	for i, want := range []struct{ what, by string }{
		{"changed settings: watched hosts [api.example.com]", "dashboard"},
		{"created a dashboard sign-in link", me},
		{"cleared the traffic log (0 flows)", me},
		{"changed settings: credentials kept in the log on", me},
		{`added mock m1 "Items"`, me},
	} {
		if c := changes[i]; c.What != want.what || !strings.Contains(c.By, want.by) {
			t.Errorf("change %d = %q by %q; want %q by …%s", i, c.What, c.By, want.what, want.by)
		}
	}
}

// The status counts open dashboards (event streams signed in with a
// session), so a restart can open one again; the CLI's streams don't count.
func TestStatusCountsOpenDashboards(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := newTestServer(t, ln.Addr().String())
	srv := httptest.NewUnstartedServer(s.Handler())
	srv.Listener.Close()
	srv.Listener = ln
	srv.Start()
	defer srv.Close()
	token := map[string]string{"X-Mock-Token": testToken}
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	do := func(req *http.Request) *http.Response {
		t.Helper()
		resp, err := noRedirect.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	get := func(path string, header map[string]string, cookie *http.Cookie) *http.Request {
		req, _ := http.NewRequest("GET", srv.URL+path, nil)
		for k, v := range header {
			req.Header.Set(k, v)
		}
		if cookie != nil {
			req.AddCookie(cookie)
		}
		return req
	}
	dashboards := func() int64 {
		t.Helper()
		var st Status
		resp := do(get("/api/status", token, nil))
		defer resp.Body.Close()
		json.NewDecoder(resp.Body).Decode(&st)
		return st.Dashboards
	}
	open := func(header map[string]string, cookie *http.Cookie) context.CancelFunc {
		t.Helper()
		ctx, cancel := context.WithCancel(context.Background())
		resp := do(get("/api/events", header, cookie).WithContext(ctx))
		buf := make([]byte, 16)
		resp.Body.Read(buf) // ": connected"
		return func() { cancel(); resp.Body.Close() }
	}
	waitFor := func(want int64) {
		t.Helper()
		for i := 0; i < 100 && dashboards() != want; i++ {
			time.Sleep(10 * time.Millisecond)
		}
		if got := dashboards(); got != want {
			t.Fatalf("dashboards = %d, want %d", got, want)
		}
	}

	closeCLI := open(token, nil) // `mock log -f`
	defer closeCLI()
	waitFor(0)

	req, _ := http.NewRequest("POST", srv.URL+"/api/login-code", nil)
	req.Header.Set("X-Mock-Token", testToken)
	var code struct{ URL string }
	resp := do(req)
	json.NewDecoder(resp.Body).Decode(&code)
	resp.Body.Close()
	var session *http.Cookie
	for _, c := range do(get(code.URL, nil, nil)).Cookies() {
		session = c
	}
	closeDashboard := open(nil, session)
	waitFor(1)
	closeDashboard()
	waitFor(0)
}

// Pinning through the API: the flow survives Clear, and the change is recorded.
func TestPinAFlow(t *testing.T) {
	s := newTestServer(t, "127.0.0.1:8890")
	h := s.Handler()
	f := s.Flows.Begin(httptest.NewRequest("GET", "https://api.example.com/items", nil))
	s.Flows.Finish(f, nil)
	call := func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://127.0.0.1:8890"+path, strings.NewReader(body))
		r.Host = "127.0.0.1:8890"
		r.Header.Set("X-Mock-Token", testToken)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if w := call("POST", "/api/flows/1/pin", `{"pinned":true}`); w.Code != 200 || !strings.Contains(w.Body.String(), `"pinned":true`) {
		t.Fatalf("pin: %d %s", w.Code, w.Body.String())
	}
	if w := call("POST", "/api/flows/1/pin", `{}`); w.Code != http.StatusBadRequest {
		t.Errorf("pin without a value: %d", w.Code)
	}
	if w := call("POST", "/api/flows/99/pin", `{"pinned":true}`); w.Code != http.StatusNotFound {
		t.Errorf("pin an unknown flow: %d", w.Code)
	}
	call("DELETE", "/api/flows", "")
	if list, _ := s.Flows.List(0, 0); len(list) != 1 || !list[0].Pinned {
		t.Fatalf("after Clear: %+v", list)
	}
	var st Status
	json.Unmarshal(call("GET", "/api/status", "").Body.Bytes(), &st)
	if st.Pinned != 1 {
		t.Errorf("status pinned = %d", st.Pinned)
	}
	if ch := s.Changes(); len(ch) < 2 || ch[1].What != "pinned flow f-000001 (GET https://api.example.com/items)" {
		t.Errorf("changes = %+v", ch)
	}
}

// Groups through the API: create, move a mock in with a layout, switch the
// group off, rename, delete; each change is recorded.
func TestGroupsAPI(t *testing.T) {
	s := newTestServer(t, "127.0.0.1:8890")
	h := s.Handler()
	call := func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://127.0.0.1:8890"+path, strings.NewReader(body))
		r.Host = "127.0.0.1:8890"
		r.Header.Set("X-Mock-Token", testToken)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	call("POST", "/api/mocks", `{"host":"h","path":"/a","body":"a"}`)
	call("POST", "/api/mocks", `{"host":"h","path":"/b","body":"b"}`)
	if w := call("POST", "/api/groups", `{"name":"Launch fails"}`); w.Code != 200 || !strings.Contains(w.Body.String(), `"id":"g1"`) {
		t.Fatalf("create group: %d %s", w.Code, w.Body.String())
	}
	if w := call("POST", "/api/groups", `{"name":""}`); w.Code != http.StatusBadRequest {
		t.Errorf("a group without a name: %d", w.Code)
	}
	w := call("PUT", "/api/mocks/layout", `{"groups":["g1"],"mocks":[{"id":"m2","group":"g1"},{"id":"m1","group":""}]}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"groups":[{"id":"g1","name":"Launch fails"}]`) {
		t.Fatalf("layout: %d %s", w.Code, w.Body.String())
	}
	if l := s.Mocks.List(); l[0].ID != "m2" || l[0].Group != "g1" {
		t.Errorf("after layout: %+v", l)
	}
	if w := call("PUT", "/api/mocks/layout", `{"groups":["g1"],"mocks":[{"id":"m2","group":"g1"}]}`); w.Code != http.StatusBadRequest {
		t.Errorf("a layout missing a mock: %d", w.Code)
	}
	if w := call("POST", "/api/groups/g1/enabled", `{"enabled":false}`); w.Code != 200 || !strings.Contains(w.Body.String(), `"id":"m2"`) {
		t.Errorf("group off: %d %s", w.Code, w.Body.String())
	}
	if w := call("PUT", "/api/groups/g1", `{"name":"Launch errors"}`); w.Code != 200 {
		t.Errorf("rename: %d %s", w.Code, w.Body.String())
	}
	if w := call("DELETE", "/api/groups/g9", ""); w.Code != http.StatusNotFound {
		t.Errorf("delete an unknown group: %d", w.Code)
	}
	if w := call("DELETE", "/api/groups/g1", ""); w.Code != 200 {
		t.Errorf("delete: %d", w.Code)
	}
	var what []string
	for _, c := range s.Changes() {
		what = append(what, c.What)
	}
	for _, want := range []string{`created group g1 "Launch fails"`, "rearranged the mocks (order and groups)", "switched off group g1 (1 mocks)", `renamed group g1 to "Launch errors"`, "deleted group g1 (its mocks were kept)"} {
		if !slices.Contains(what, want) {
			t.Errorf("change %q not recorded in %q", want, what)
		}
	}
}

// The dashboard's proxy switch: standalone mode only, through the hooks
// mock serve provides, and recorded like every change.
func TestMacOSProxySwitch(t *testing.T) {
	s := newTestServer(t, "127.0.0.1:8890")
	var calls []bool
	state := MacOSProxy{HTTPS: "direct", HTTP: "direct"}
	s.MacOSProxy = func() MacOSProxy { return state }
	s.SetMacOSProxy = func(on bool) ([]string, error) {
		calls = append(calls, on)
		state.ToMock = on
		if on {
			state.HTTPS = "127.0.0.1:8899"
			return []string{"Wi-Fi: HTTPS proxy → 127.0.0.1:8899"}, nil
		}
		state.HTTPS = "direct"
		return nil, nil
	}
	h := s.Handler()
	call := func(body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "http://127.0.0.1:8890/api/macos-proxy", strings.NewReader(body))
		r.Host = "127.0.0.1:8890"
		r.Header.Set("X-Mock-Token", testToken)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	// No mode chosen (a dev server): the Mac is never repointed.
	if w := call(`{"on":true}`); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "mock setup") || len(calls) != 0 {
		t.Fatalf("without a mode: %d %s (calls %v)", w.Code, w.Body.String(), calls)
	}
	s.Settings.Update(func(c *settings.Config) { c.Mode = settings.ModeCharles })
	if w := call(`{"on":true}`); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "Charles") || len(calls) != 0 {
		t.Fatalf("in Charles mode: %d %s", w.Code, w.Body.String())
	}
	s.Settings.Update(func(c *settings.Config) { c.Mode = settings.ModeStandalone })
	w := call(`{"on":true}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"to_mock":true`) || !strings.Contains(w.Body.String(), "Wi-Fi") {
		t.Fatalf("on: %d %s", w.Code, w.Body.String())
	}
	if w := call(`{"on":false}`); w.Code != 200 || !strings.Contains(w.Body.String(), `"changed":[]`) {
		t.Fatalf("off: %d %s", w.Code, w.Body.String())
	}
	if w := call(`{}`); w.Code != http.StatusBadRequest {
		t.Errorf("no value: %d", w.Code)
	}
	if !slices.Equal(calls, []bool{true, false}) {
		t.Errorf("calls = %v", calls)
	}
	var st Status
	json.Unmarshal(req(h, "GET", "/api/status", map[string]string{"X-Mock-Token": testToken}, nil).Body.Bytes(), &st)
	if st.MacOSProxy == nil || st.MacOSProxy.ToMock {
		t.Errorf("status macos_proxy = %+v", st.MacOSProxy)
	}
	var what []string
	for _, c := range s.Changes() {
		what = append(what, c.What)
	}
	for _, want := range []string{"pointed the macOS proxy at mock", "turned the macOS proxy to mock off (settings from before put back)"} {
		if !slices.Contains(what, want) {
			t.Errorf("change %q not recorded: %q", want, what)
		}
	}
}
