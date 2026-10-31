package engine

import (
	"bufio"
	"context"
	"crypto"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/net/websocket"

	"github.com/Antimatterr/mockctl/internal/events"
	"github.com/Antimatterr/mockctl/internal/flowlog"
	"github.com/Antimatterr/mockctl/internal/hold"
	"github.com/Antimatterr/mockctl/internal/httpmsg"
	"github.com/Antimatterr/mockctl/internal/plumbing"
	"github.com/Antimatterr/mockctl/internal/rules"
	"github.com/Antimatterr/mockctl/internal/uimocks"
)

const upstreamBody = `{"z":1,"a":{"b":2}}`

// harness runs a real TLS upstream behind the proxy, with a client that
// trusts both the proxy's test CA and the upstream certificate.
type harness struct {
	t        *testing.T
	mocks    *uimocks.Store
	holds    *hold.Registry
	flows    *flowlog.Log
	eng      *Engine
	ca       tls.Certificate
	upstream *httptest.Server
	proxyURL string
	client   *http.Client

	mu   sync.Mutex
	seen []seenRequest
}

type seenRequest struct {
	Method, Path string
	Header       http.Header
	Body         string
}

func newHarness(t *testing.T, pauseTimeout time.Duration) *harness {
	t.Helper()
	return newHarnessCA(t, pauseTimeout, nil)
}

// newHarnessCA lets a test change the CA the engine signs with.
func newHarnessCA(t *testing.T, pauseTimeout time.Duration, wrap func(tls.Certificate) tls.Certificate) *harness {
	t.Helper()
	h := &harness{t: t}
	mux := http.NewServeMux()
	mux.Handle("/ws", websocket.Handler(func(ws *websocket.Conn) { io.Copy(ws, ws) }))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		h.mu.Lock()
		h.seen = append(h.seen, seenRequest{r.Method, r.URL.Path, r.Header.Clone(), string(b)})
		h.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, upstreamBody)
	})
	h.upstream = httptest.NewTLSServer(mux)
	t.Cleanup(h.upstream.Close)

	bus := events.NewBus()
	rs := rules.NewHolder()
	var err error
	if h.mocks, err = uimocks.Open(filepath.Join(t.TempDir(), "mocks.json"), rs, bus); err != nil {
		t.Fatal(err)
	}
	h.holds = hold.New(bus)
	h.flows = flowlog.New(bus)
	certPEM, keyPEM, err := plumbing.GenerateCA("test CA")
	if err != nil {
		t.Fatal(err)
	}
	if h.ca, err = tls.X509KeyPair(certPEM, keyPEM); err != nil {
		t.Fatal(err)
	}
	h.ca.Leaf, _ = x509.ParseCertificate(h.ca.Certificate[0])
	engineCA := h.ca
	if wrap != nil {
		engineCA = wrap(h.ca)
	}
	h.eng, err = New(Config{CA: engineCA, UpstreamInsecure: true, PauseTimeout: pauseTimeout, Logf: t.Logf}, rs, h.holds, h.flows)
	if err != nil {
		t.Fatal(err)
	}
	proxy := httptest.NewServer(h.eng.Handler())
	t.Cleanup(proxy.Close)
	h.proxyURL = proxy.URL

	pool := x509.NewCertPool()
	pool.AddCert(h.ca.Leaf)
	pool.AddCert(h.upstream.Certificate())
	pu, _ := url.Parse(proxy.URL)
	h.client = &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{Proxy: http.ProxyURL(pu), TLSClientConfig: &tls.Config{RootCAs: pool}}}
	return h
}

func (h *harness) mock(in uimocks.Input) uimocks.Mock {
	h.t.Helper()
	if in.Host == "" {
		in.Host = "127.0.0.1"
	}
	m, err := h.mocks.Create(in)
	if err != nil {
		h.t.Fatal(err)
	}
	return m
}

type result struct {
	status int
	header http.Header
	body   string
	err    error
}

func (h *harness) do(method, path, body string, header map[string]string) result {
	req, _ := http.NewRequest(method, h.upstream.URL+path, strings.NewReader(body))
	for k, v := range header {
		req.Header.Set(k, v)
	}
	resp, err := h.client.Do(req)
	if err != nil {
		return result{err: err}
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	return result{resp.StatusCode, resp.Header, string(b), err}
}

func (h *harness) mustDo(method, path, body string) result {
	h.t.Helper()
	r := h.do(method, path, body, nil)
	if r.err != nil {
		h.t.Fatalf("%s %s: %v", method, path, r.err)
	}
	return r
}

func (h *harness) seenCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.seen)
}

func (h *harness) lastSeen() seenRequest {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.seen[len(h.seen)-1]
}

func ptr(s string) *string { return &s }

func TestResponseMockNeverHitsServer(t *testing.T) {
	h := newHarness(t, time.Minute)
	m := h.mock(uimocks.Input{Method: "POST", Path: "/app/api/items/list", Status: 201,
		Headers: map[string]string{"X-Extra": "1"}, Body: ptr(`{"resources":[]}`)})

	r := h.mustDo("POST", "/App/Api/Items/List", "")
	if r.status != 201 || r.body != `{"resources":[]}` {
		t.Fatalf("got %d %q", r.status, r.body)
	}
	if r.header.Get("X-Mockctl-Rule") != "ui/"+m.ID || r.header.Get("X-Extra") != "1" ||
		!strings.HasPrefix(r.header.Get("Content-Type"), "application/json") {
		t.Errorf("headers = %v", r.header)
	}
	if h.seenCount() != 0 {
		t.Error("a mocked request reached the server")
	}
	if got := h.mocks.List()[0].Hits; got != 1 {
		t.Errorf("hits = %d", got)
	}
	// Other methods and switched-off mocks go to the server.
	if r := h.mustDo("GET", "/App/Api/Items/List", ""); r.body != upstreamBody {
		t.Errorf("GET body = %q", r.body)
	}
	h.mocks.SetEnabled(m.ID, false)
	if r := h.mustDo("POST", "/App/Api/Items/List", ""); r.body != upstreamBody {
		t.Errorf("after switching off, body = %q", r.body)
	}
}

func TestFirstResponseMockWins(t *testing.T) {
	h := newHarness(t, time.Minute)
	h.mock(uimocks.Input{Path: "/x", Body: ptr("first")})
	h.mock(uimocks.Input{Path: "/**", Body: ptr("second")})
	if r := h.mustDo("GET", "/x", ""); r.body != "first" {
		t.Errorf("body = %q", r.body)
	}
	if r := h.mustDo("GET", "/y", ""); r.body != "second" {
		t.Errorf("body = %q", r.body)
	}
}

func TestRequestMockReplacesBodyAndHeaders(t *testing.T) {
	h := newHarness(t, time.Minute)
	h.mock(uimocks.Input{Kind: "request", Method: "POST", Path: "/Machines/*",
		Headers: map[string]string{"X-Edited": "yes"}, RemoveHeaders: []string{"X-Drop"}, Body: ptr(`{"force":true}`)})
	r := h.do("POST", "/Machines/ShutDown", `{"force":false}`, map[string]string{"X-Drop": "1"})
	if r.err != nil || r.body != upstreamBody {
		t.Fatalf("client: %+v", r)
	}
	got := h.lastSeen()
	if got.Body != `{"force":true}` || got.Header.Get("X-Edited") != "yes" || got.Header.Get("X-Drop") != "" {
		t.Errorf("upstream saw %q %v", got.Body, got.Header)
	}
	list, _ := h.flows.List(0, 0)
	if d, _ := h.flows.Get(list[0].ID); d.OriginalRequest == nil || !strings.Contains(d.OriginalRequest.Body, "false") {
		t.Errorf("original request not recorded: %+v", d.OriginalRequest)
	}
}

func TestPauseRequestEditThenResume(t *testing.T) {
	h := newHarness(t, time.Minute)
	h.mock(uimocks.Input{Kind: "pause", Method: "POST", Path: "/Machines/ShutDown"})
	done := make(chan result, 1)
	go func() { done <- h.do("POST", "/Machines/ShutDown", `{"machine":"vm1","force":false}`, nil) }()

	d, err := h.holds.Wait(context.Background(), 5*time.Second, "")
	if err != nil || d == nil {
		t.Fatalf("wait: %v %v", d, err)
	}
	if d.Phase != hold.Request || !strings.Contains(d.Message.Body, `"vm1"`) {
		t.Fatalf("held = %+v", d)
	}
	if _, err := h.holds.Edit("1", &httpmsg.Edit{
		SetHeaders: map[string]string{"X-Edited": "1"},
		JSONSet:    []httpmsg.JSONSetOp{{Path: "force", Value: json.RawMessage(`true`)}},
	}); err != nil {
		t.Fatal(err)
	}
	h.holds.Resume(d.ID)
	if r := <-done; r.err != nil || r.status != 200 {
		t.Fatalf("client: %+v", r)
	}
	if got := h.lastSeen(); got.Body != `{"machine":"vm1","force":true}` || got.Header.Get("X-Edited") != "1" {
		t.Errorf("upstream saw %q %v", got.Body, got.Header)
	}
}

func TestPauseResponseEditStatus(t *testing.T) {
	h := newHarness(t, time.Minute)
	h.mock(uimocks.Input{Kind: "pause", Phase: "response", Path: "/data"})
	done := make(chan result, 1)
	go func() { done <- h.do("GET", "/data", "", nil) }()
	d, _ := h.holds.Wait(context.Background(), 5*time.Second, "")
	if d == nil || d.Phase != hold.Response || d.Message.Status != 200 || d.Request == nil {
		t.Fatalf("held = %+v", d)
	}
	body := `{"error":"maintenance"}`
	if _, err := h.holds.Edit(d.ID, &httpmsg.Edit{Status: 503, Body: &body}); err != nil {
		t.Fatal(err)
	}
	h.holds.Resume(d.ID)
	if r := <-done; r.status != 503 || r.body != body {
		t.Fatalf("client got %d %q", r.status, r.body)
	}
}

func TestKillHeldRequestDropsConnection(t *testing.T) {
	h := newHarness(t, time.Minute)
	h.mock(uimocks.Input{Kind: "pause", Path: "/x"})
	done := make(chan result, 1)
	go func() { done <- h.do("GET", "/x", "", nil) }()
	d, _ := h.holds.Wait(context.Background(), 5*time.Second, "")
	if d == nil {
		t.Fatal("nothing held")
	}
	h.holds.Kill(d.ID)
	if r := <-done; r.err == nil {
		t.Fatalf("client got a response after kill: %d %q", r.status, r.body)
	}
	if h.seenCount() != 0 {
		t.Error("killed request reached the server")
	}
}

// A killed flow must look like a network failure to the client, in a
// decrypted tunnel and for plain HTTP (where net/http writes the reply).
func TestKillDropsConnection(t *testing.T) {
	for _, phase := range []string{"request", "response"} {
		for _, scheme := range []string{"https", "http"} {
			t.Run(phase+"/"+scheme, func(t *testing.T) {
				h := newHarness(t, time.Minute)
				h.mock(uimocks.Input{Host: "kill.test", Path: "/x", Body: ptr("mocked")})
				h.mock(uimocks.Input{Kind: "pause", Phase: phase, Host: "kill.test", Path: "/x"})
				done := make(chan result, 1)
				go func() {
					resp, err := h.client.Get(scheme + "://kill.test/x")
					if err != nil {
						done <- result{err: err}
						return
					}
					defer resp.Body.Close()
					b, err := io.ReadAll(resp.Body)
					done <- result{status: resp.StatusCode, body: string(b), err: err}
				}()
				d, _ := h.holds.Wait(context.Background(), 5*time.Second, "")
				if d == nil {
					t.Fatal("nothing held")
				}
				h.holds.Kill(d.ID)
				if r := <-done; r.err == nil {
					t.Fatalf("client got a complete response after the kill: %d %q", r.status, r.body)
				}
				if f, _ := h.flows.List(0, 0); len(f) != 1 || !contains(f[0].Actions, "KILLED") || f[0].State != "done" {
					t.Errorf("flow after kill: %+v", f)
				}
			})
		}
	}
}

func TestPauseAutoReleases(t *testing.T) {
	h := newHarness(t, 200*time.Millisecond)
	h.mock(uimocks.Input{Kind: "pause", Path: "/x"})
	if r := h.mustDo("GET", "/x", ""); r.status != 200 {
		t.Fatalf("status %d", r.status)
	}
	f, _ := h.flows.List(0, 0)
	if !contains(f[0].Actions, "AUTO_RELEASED") {
		t.Errorf("actions = %v", f[0].Actions)
	}
}

func TestUnwatchedHostIsTunneled(t *testing.T) {
	h := newHarness(t, time.Minute)
	h.mock(uimocks.Input{Host: "example.invalid", Path: "/**", Body: ptr("mocked")})
	if r := h.mustDo("GET", "/anything", ""); r.body != upstreamBody {
		t.Fatalf("body = %q", r.body)
	}
	if n := h.flows.Total(); n != 0 {
		t.Errorf("tunneled traffic was logged (%d flows)", n)
	}
}

func TestPreflightIsNotMocked(t *testing.T) {
	h := newHarness(t, time.Minute)
	h.mock(uimocks.Input{Path: "/x", Body: ptr("mocked")})
	pre := h.do("OPTIONS", "/x", "", map[string]string{"Origin": "https://other.example", "Access-Control-Request-Method": "POST"})
	if pre.err != nil || pre.body == "mocked" {
		t.Fatalf("preflight was mocked: %+v", pre)
	}
	// An unrelated website never gets CORS access to a mocked response.
	r := h.do("GET", "/x", "", map[string]string{"Origin": "https://evil.example"})
	if r.body != "mocked" || r.header.Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("cross-site origin was let in: %v", r.header)
	}
}

func TestCORSOnlyForSameSite(t *testing.T) {
	cases := map[string]bool{
		"https://app.example.com":     true,  // same site as the request host
		"https://evil.example":        false, // unrelated website
		"https://example.com.evil.io": false,
	}
	for origin, want := range cases {
		req := httptest.NewRequest("GET", "https://api.example.com/x", nil)
		req.Header.Set("Origin", origin)
		resp := &http.Response{Header: http.Header{}}
		addCORS(req, resp)
		if got := resp.Header.Get("Access-Control-Allow-Origin") == origin; got != want {
			t.Errorf("origin %s: allowed=%v, want %v", origin, got, want)
		}
	}
}

func TestProxyRefusesItsOwnPorts(t *testing.T) {
	control := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "secret") }))
	defer control.Close()
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(control.URL, "http://"))
	h := newHarness(t, time.Minute)
	h.eng.SetWatch([]string{"127.0.0.1"}) // plain-HTTP requests are only handled for watched hosts
	h.eng.blocked[port] = true
	pu, _ := url.Parse(h.proxyURL)
	c := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{Proxy: http.ProxyURL(pu)}}
	resp, err := c.Get(control.URL)
	if err == nil {
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if strings.Contains(string(b), "secret") {
			t.Fatal("the proxy relayed a request to a blocked loopback port")
		}
	}
	// A CONNECT to the blocked port is refused, decrypted (watched) or not.
	for _, watch := range [][]string{{"127.0.0.1"}, nil} {
		h.eng.SetWatch(watch)
		conn, err := net.Dial("tcp", strings.TrimPrefix(h.proxyURL, "http://"))
		if err != nil {
			t.Fatal(err)
		}
		conn.SetDeadline(time.Now().Add(5 * time.Second))
		io.WriteString(conn, "CONNECT 127.0.0.1:"+port+" HTTP/1.1\r\nHost: 127.0.0.1:"+port+"\r\n\r\n")
		if r, err := http.ReadResponse(bufio.NewReader(conn), nil); err == nil && r.StatusCode == 200 {
			t.Errorf("watch=%v: the proxy accepted a CONNECT to a blocked loopback port", watch)
		}
		conn.Close()
	}
}

func TestCertStoreGeneratesOncePerHost(t *testing.T) {
	s := newCertStore(2)
	var gens int
	var mu sync.Mutex
	gen := func() (*tls.Certificate, error) {
		mu.Lock()
		gens++
		mu.Unlock()
		time.Sleep(20 * time.Millisecond)
		return &tls.Certificate{}, nil
	}
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); s.Fetch("a", gen) }()
	}
	wg.Wait()
	if gens != 1 {
		t.Errorf("generated %d times for one host, want 1", gens)
	}
	s.Fetch("b", gen)
	s.Fetch("c", gen) // evicts "a" (capacity 2)
	if _, ok := s.m["a"]; ok || len(s.m) != 2 {
		t.Errorf("cache not bounded: %d entries", len(s.m))
	}
}

func TestWatchedHostIsLoggedWithoutMocks(t *testing.T) {
	h := newHarness(t, time.Minute)
	if err := h.eng.SetWatch([]string{"127.0.0.*"}); err != nil {
		t.Fatal(err)
	}
	if r := h.mustDo("GET", "/plain", ""); r.body != upstreamBody {
		t.Fatalf("body = %q", r.body)
	}
	list, _ := h.flows.List(0, 0)
	if len(list) != 1 || list[0].Actions[0] != "PASS" || list[0].ContentType != "application/json" {
		t.Fatalf("flows = %+v", list)
	}
	if d, _ := h.flows.Get(list[0].ID); d.Response == nil || d.Response.Body == "" {
		t.Errorf("JSON body of a watched host should be logged: %+v", d.Response)
	}
	for ct, want := range map[string]bodyLog{
		"application/json; charset=utf-8": logBody, "": logBody, "text/plain": logBody,
		"application/javascript": logNoBody, "text/css": logNoBody, "image/png": logNoBody, "font/woff2": logNoBody,
		"application/x-vendor-config": logIfText, "application/yaml": logIfText, // decided by the body
	} {
		if got := bodyLogFor(ct); got != want {
			t.Errorf("bodyLogFor(%q) = %d, want %d", ct, got, want)
		}
	}
	if !looksLikeText([]byte("[Settings]\nName=demo\n")) || !looksLikeText([]byte("caf\xc3")) || looksLikeText([]byte("\x89PNG\x00\x01")) {
		t.Error("looksLikeText is off")
	}
}

// WebSockets on a decrypted host must keep working.
func TestWebSocketThroughDecryptedHost(t *testing.T) {
	h := newHarness(t, time.Minute)
	h.eng.SetWatch([]string{"127.0.0.1"})
	target := strings.TrimPrefix(h.upstream.URL, "https://")
	conn, err := net.DialTimeout("tcp", strings.TrimPrefix(h.proxyURL, "http://"), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(10 * time.Second))
	io.WriteString(conn, "CONNECT "+target+" HTTP/1.1\r\nHost: "+target+"\r\n\r\n")
	if resp, err := http.ReadResponse(bufio.NewReader(conn), nil); err != nil || resp.StatusCode != 200 {
		t.Fatalf("CONNECT: %v %v", resp, err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(h.ca.Leaf)
	cfg, _ := websocket.NewConfig("wss://"+target+"/ws", "https://"+target)
	ws, err := websocket.NewClient(cfg, tls.Client(conn, &tls.Config{RootCAs: pool, ServerName: "127.0.0.1"}))
	if err != nil {
		t.Fatalf("websocket handshake through the proxy: %v", err)
	}
	ws.Write([]byte("ping"))
	buf := make([]byte, 16)
	if n, err := ws.Read(buf); err != nil || string(buf[:n]) != "ping" {
		t.Fatalf("echo = %q, %v", buf[:n], err)
	}
}

func contains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

// A client that refuses mock's certificate (a pinned app, a VPN client) must
// not be locked out of a merely watched host: after two refusals the host is
// passed through untouched. A host with a mock stays decrypted.
func TestClientsRefusingMocksCertificateGetPassedThrough(t *testing.T) {
	for _, mocked := range []bool{false, true} {
		t.Run(fmt.Sprintf("mocked=%v", mocked), func(t *testing.T) {
			h := newHarness(t, time.Minute)
			h.eng.SetWatch([]string{"127.0.0.1"})
			if mocked {
				h.mock(uimocks.Input{Kind: "pause", Path: "/never"})
			}
			pool := x509.NewCertPool()
			pool.AddCert(h.upstream.Certificate()) // trusts the real server only, like a pinned client
			pu, _ := url.Parse(h.proxyURL)
			pinned := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{
				Proxy: http.ProxyURL(pu), TLSClientConfig: &tls.Config{RootCAs: pool}, DisableKeepAlives: true,
			}}
			get := func() error {
				resp, err := pinned.Get(h.upstream.URL + "/x")
				if err == nil {
					resp.Body.Close()
				}
				return err
			}
			for i := 1; i <= 2; i++ {
				if err := get(); err == nil {
					t.Fatalf("attempt %d: the client accepted mock's certificate", i)
				}
				deadline := time.Now().Add(2 * time.Second)
				for h.eng.refusals("127.0.0.1") < i && time.Now().Before(deadline) {
					time.Sleep(10 * time.Millisecond)
				}
				if got := h.eng.refusals("127.0.0.1"); got < i {
					t.Fatalf("attempt %d: refusals recorded = %d", i, got)
				}
			}
			err := get()
			if mocked && err == nil {
				t.Fatal("a host with a mock was passed through")
			}
			if !mocked && err != nil {
				t.Fatalf("still decrypted after two refusals: %v", err)
			}
			if got := h.eng.Refused(); len(got) != 1 || got[0].Host != "127.0.0.1" || got[0].PassedThrough == mocked {
				t.Errorf("Refused() = %+v", got)
			}
		})
	}
}

func (e *Engine) refusals(host string) int {
	e.refusedMu.Lock()
	defer e.refusedMu.Unlock()
	if r := e.refused[host]; r != nil {
		return r.Count
	}
	return 0
}

// Cookie and authorization values reach the server and the client unchanged,
// but the traffic log keeps them hidden unless asked to keep them.
func TestCredentialsHiddenInTheLog(t *testing.T) {
	h := newHarness(t, time.Minute)
	h.eng.SetWatch([]string{"127.0.0.1"})
	secrets := map[string]string{"Cookie": "sid=s3cret", "Authorization": "Bearer s3cret"}
	logged := func() *flowlog.Detail {
		t.Helper()
		var d *flowlog.Detail
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if list, _ := h.flows.List(0, 0); len(list) > 0 && list[len(list)-1].State == "done" {
				d, _ = h.flows.Get(list[len(list)-1].ID)
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if d == nil || d.Request == nil {
			t.Fatal("no finished flow")
		}
		return d
	}

	if r := h.do("GET", "/x", "", secrets); r.err != nil {
		t.Fatal(r.err)
	}
	if got := h.lastSeen().Header.Get("Cookie"); got != "sid=s3cret" {
		t.Fatalf("the server got Cookie %q, want the real value", got)
	}
	d := logged()
	if c, a := d.Request.Headers["Cookie"], d.Request.Headers["Authorization"]; len(c) != 1 || c[0] != "sid=[hidden]" || len(a) != 1 || a[0] != "Bearer [hidden]" {
		t.Errorf("logged Cookie %q, Authorization %q; want them hidden", c, a)
	}

	h.eng.SetKeepCredentials(true)
	if r := h.do("GET", "/y", "", secrets); r.err != nil {
		t.Fatal(r.err)
	}
	if c := logged().Request.Headers["Cookie"]; len(c) != 1 || c[0] != "sid=s3cret" {
		t.Errorf("with credentials kept, logged Cookie %q", c)
	}
}

// opaqueSigner hides the key's type, like a Keychain key that can only be
// asked to sign.
type opaqueSigner struct{ crypto.Signer }

func TestDecryptsWithAKeyItCanOnlyAskToSign(t *testing.T) {
	signs := 0
	h := newHarnessCA(t, time.Minute, func(ca tls.Certificate) tls.Certificate {
		ca.PrivateKey = countingSigner{opaqueSigner{ca.PrivateKey.(crypto.Signer)}, &signs}
		return ca
	})
	h.mock(uimocks.Input{Path: "/x", Body: ptr("mocked")})
	if r := h.mustDo("GET", "/x", ""); r.body != "mocked" {
		t.Fatalf("body = %q", r.body)
	}
	h.mustDo("GET", "/x", "")
	if signs != 1 {
		t.Errorf("CA signed %d times, want 1 (the site certificate is cached)", signs)
	}
}

type countingSigner struct {
	crypto.Signer
	n *int
}

func (c countingSigner) Sign(r io.Reader, digest []byte, opts crypto.SignerOpts) ([]byte, error) {
	*c.n++
	return c.Signer.Sign(r, digest, opts)
}
