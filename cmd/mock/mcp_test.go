package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// runServe starts a real mock serve in a temporary root and points api() at it.
func runServe(t *testing.T) (proxyAddr string) {
	t.Helper()
	savedRoot, savedAPI := flagRoot, flagAPI
	flagRoot = t.TempDir()
	o := serveOptions{proxyAddr: freeAddr(t), controlAddr: freeAddr(t), pauseTimeout: time.Minute}
	flagAPI = "http://" + o.controlAddr
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serve(ctx, o) }()
	t.Cleanup(func() {
		cancel()
		<-done
		flagRoot, flagAPI = savedRoot, savedAPI
	})
	for i := 0; i < 100; i++ {
		if _, err := os.Stat(filepath.Join(flagRoot, "state", "token")); err == nil {
			return o.proxyAddr
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("mock serve did not start")
	return ""
}

type mcpTest struct {
	t  *testing.T
	cs *mcp.ClientSession
}

func connectMCP(t *testing.T) *mcpTest {
	t.Helper()
	ct, st := mcp.NewInMemoryTransports()
	ctx := context.Background()
	if _, err := newMCPServer().Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return &mcpTest{t, cs}
}

// call runs a tool and returns its result text and whether it is an error.
func (m *mcpTest) call(name string, args map[string]any) (string, bool) {
	m.t.Helper()
	res, err := m.cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		m.t.Fatalf("%s: %v", name, err)
	}
	var text strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			text.WriteString(tc.Text)
		}
	}
	return text.String(), res.IsError
}

// ok runs a tool that must succeed and decodes its JSON result into out.
func (m *mcpTest) ok(name string, args map[string]any, out any) {
	m.t.Helper()
	text, isErr := m.call(name, args)
	if isErr {
		m.t.Fatalf("%s(%v) failed: %s", name, args, text)
	}
	if out != nil {
		if err := json.Unmarshal([]byte(text), out); err != nil {
			m.t.Fatalf("%s: result is not JSON (%v): %s", name, err, text)
		}
	}
}

// The tools offered, and the ones deliberately missing: nothing that changes
// macOS or turns on capture of credentials.
func TestMCPToolSet(t *testing.T) {
	m := connectMCP(t)
	res, err := m.cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range res.Tools {
		names = append(names, tool.Name)
		if tool.Description == "" || tool.Annotations == nil {
			t.Errorf("%s: needs a description and annotations", tool.Name)
		}
		for _, banned := range []string{"proxy", "trust", "mode", "credential", "agent", "login", "uninstall", "restart"} {
			if strings.Contains(tool.Name, banned) {
				t.Errorf("tool %s must not be offered over MCP", tool.Name)
			}
		}
	}
	slices.Sort(names)
	want := []string{"add_mock", "clear_traffic", "delete_mock", "edit_held", "get_flow", "get_held", "get_mock", "kill_held", "list_flows",
		"list_held", "list_mocks", "pin_flow", "recent_changes", "resume_held", "set_group_enabled", "set_mock_enabled", "set_watch", "status", "update_mock",
		"wait_for_held"}
	if !slices.Equal(names, want) {
		t.Errorf("tools = %v\nwant    %v", names, want)
	}
	for _, tool := range res.Tools {
		readOnly := tool.Annotations.ReadOnlyHint
		changes := slices.Contains([]string{"add_mock", "clear_traffic", "pin_flow", "set_group_enabled", "update_mock", "set_mock_enabled", "delete_mock", "edit_held", "resume_held", "kill_held", "set_watch"}, tool.Name)
		if readOnly == changes {
			t.Errorf("%s: readOnlyHint = %v", tool.Name, readOnly)
		}
	}
}

func TestMCPWithoutServe(t *testing.T) {
	savedRoot, savedAPI := flagRoot, flagAPI
	t.Cleanup(func() { flagRoot, flagAPI = savedRoot, savedAPI })
	flagRoot, flagAPI = t.TempDir(), defaultAPI
	m := connectMCP(t)
	if text, isErr := m.call("status", nil); !isErr || !strings.Contains(text, "isn't running") {
		t.Errorf("status with no mock serve = %q (error %v)", text, isErr)
	}
}

// The pause & edit loop end to end: a real request through the proxy is held,
// waited for, edited and released, and the client gets the edited response.
func TestMCPPauseAndEdit(t *testing.T) {
	proxyAddr := runServe(t)
	m := connectMCP(t)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"items":[{"name":"one","status":"ok"}],"note":"`+strings.Repeat("x", 200)+`"}`)
	}))
	defer upstream.Close()
	up, _ := url.Parse(upstream.URL)

	var st map[string]any
	m.ok("status", nil, &st)
	if st["proxy"] != proxyAddr || st["credentials_hidden"] != true {
		t.Fatalf("status = %v", st)
	}

	var pause map[string]any
	m.ok("add_mock", map[string]any{"kind": "pause", "phase": "response", "host": up.Hostname(), "path": "/holdings"}, &pause)
	if pause["id"] != "m1" || pause["enabled"] != true {
		t.Fatalf("add_mock = %v", pause)
	}

	type reply struct {
		status int
		body   string
		err    error
	}
	got := make(chan reply, 1)
	go func() {
		proxy, _ := url.Parse("http://" + proxyAddr)
		hc := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxy)}, Timeout: 30 * time.Second}
		resp, err := hc.Get(upstream.URL + "/holdings")
		if err != nil {
			got <- reply{err: err}
			return
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		got <- reply{status: resp.StatusCode, body: string(b)}
	}()

	var held struct {
		ID      string `json:"id"`
		Phase   string `json:"phase"`
		Message struct {
			Status int    `json:"status"`
			Body   string `json:"body"`
		} `json:"message"`
	}
	m.ok("wait_for_held", map[string]any{"timeout": "20s"}, &held)
	if held.Phase != "response" || held.Message.Status != 200 || !strings.Contains(held.Message.Body, `"ok"`) {
		t.Fatalf("held = %+v", held)
	}

	m.ok("edit_held", map[string]any{
		"id": held.ID, "status": 503,
		"json_set":    []any{map[string]any{"path": "items[0].status", "value": "FAILED"}, map[string]any{"path": "retry", "value": map[string]any{"after": 2}}},
		"json_remove": []string{"note"},
	}, nil)
	m.ok("resume_held", map[string]any{"id": held.ID}, nil)

	r := <-got
	if r.err != nil {
		t.Fatal(r.err)
	}
	if r.status != 503 || !strings.Contains(r.body, `"FAILED"`) || !strings.Contains(r.body, `"after":2`) || strings.Contains(r.body, "note") {
		t.Fatalf("client got %d %s", r.status, r.body)
	}

	// The flow is in the log, with the original response kept.
	var flows struct {
		Flows []struct {
			ID      string   `json:"id"`
			Status  int      `json:"status"`
			Rules   []string `json:"rules"`
			Actions []string `json:"actions"`
		} `json:"flows"`
	}
	waitFor(t, func() bool {
		m.ok("list_flows", map[string]any{"mocked_only": true, "path": "holdings"}, &flows)
		return len(flows.Flows) == 1 && flows.Flows[0].Status == 503
	})
	if !slices.Contains(flows.Flows[0].Rules, "ui/m1") || !slices.Contains(flows.Flows[0].Actions, "EDITED") {
		t.Errorf("flow = %+v", flows.Flows[0])
	}
	var detail struct {
		Response *struct {
			BodyCut bool `json:"body_cut"`
		} `json:"response"`
		OriginalResponse *struct {
			Status int `json:"status"`
		} `json:"original_response"`
	}
	m.ok("get_flow", map[string]any{"id": flows.Flows[0].ID, "max_body": 20}, &detail)
	if detail.Response == nil || !detail.Response.BodyCut || detail.OriginalResponse == nil || detail.OriginalResponse.Status != 200 {
		t.Errorf("get_flow = %+v", detail)
	}

	// A pinned flow survives clear_traffic, which empties the rest of the log.
	var pinned struct{ Pinned bool }
	m.ok("pin_flow", map[string]any{"id": flows.Flows[0].ID, "pinned": true}, &pinned)
	if !pinned.Pinned {
		t.Fatal("pin_flow did not pin")
	}
	var cleared map[string]int
	m.ok("clear_traffic", nil, &cleared)
	m.ok("list_flows", map[string]any{"pinned_only": true}, &flows)
	if len(flows.Flows) != 1 {
		t.Errorf("after clear_traffic: %d pinned flows listed, want 1", len(flows.Flows))
	}
	m.ok("pin_flow", map[string]any{"id": flows.Flows[0].ID, "pinned": false}, nil)
	m.ok("clear_traffic", nil, &cleared)
	m.ok("list_flows", nil, &flows)
	if len(flows.Flows) != 0 {
		t.Errorf("clear_traffic left %d flows", len(flows.Flows))
	}

	// Nothing held now: wait times out instead of failing.
	var none map[string]any
	m.ok("set_mock_enabled", map[string]any{"id": "m1", "enabled": false}, nil)
	m.ok("wait_for_held", map[string]any{"timeout": "100ms"}, &none)
	if none["timed_out"] != true {
		t.Errorf("wait with nothing held = %v", none)
	}
}

func TestMCPMocksAndWatch(t *testing.T) {
	runServe(t)
	m := connectMCP(t)

	body := `{"holdings":[` + strings.Repeat(`{"qty":1},`, 50) + `{"qty":2}]}`
	var added map[string]any
	m.ok("add_mock", map[string]any{"host": "api.example.com", "path": "/v1/holdings", "method": "GET", "body": body, "label": "holdings"}, &added)
	if added["kind"] != "response" || added["status"] != float64(200) || added["body"] != nil || added["body_size"] != float64(len(body)) {
		t.Fatalf("add_mock = %v", added)
	}
	if text, isErr := m.call("add_mock", map[string]any{"host": "api.example.com", "path": "no-slash"}); !isErr {
		t.Errorf("an invalid mock was accepted: %s", text)
	}

	var list struct{ Mocks []map[string]any }
	m.ok("list_mocks", nil, &list)
	if len(list.Mocks) != 1 || list.Mocks[0]["body"] != nil || list.Mocks[0]["body_size"] != float64(len(body)) {
		t.Fatalf("list_mocks = %v", list)
	}

	var one map[string]any
	m.ok("get_mock", map[string]any{"id": "m1"}, &one)
	if one["body"] != body || one["body_cut"] != nil {
		t.Errorf("get_mock = %v", one)
	}
	m.ok("get_mock", map[string]any{"id": "m1", "max_body": 10}, &one)
	if one["body"] != body[:10] || one["body_cut"] != true {
		t.Errorf("get_mock with max_body = %v", one)
	}

	// A second mock with the same match never answers while the first is on.
	var twin map[string]any
	m.ok("add_mock", map[string]any{"host": "api.example.com", "path": "/v1/holdings", "method": "GET", "body": "{}", "label": "v2"}, &twin)
	if twin["shadowed_by"] != "m1" {
		t.Errorf("the second mock should be shadowed by m1: %v", twin)
	}
	m.ok("delete_mock", map[string]any{"id": twin["id"]}, nil)

	// Groups: add a mock into one by name, switch the group off.
	srvGroup := func(name string) string {
		t.Helper()
		c, err := api()
		if err != nil {
			t.Fatal(err)
		}
		var g struct{ ID string }
		if err := c.Post("/api/groups", map[string]string{"name": name}, &g); err != nil {
			t.Fatal(err)
		}
		return g.ID
	}
	gid := srvGroup("Launch fails")
	var grouped map[string]any
	m.ok("add_mock", map[string]any{"host": "api.example.com", "path": "/v1/launch", "body": "{}", "group": "launch FAILS"}, &grouped)
	if grouped["group"] != gid {
		t.Errorf("add_mock with a group name: %v", grouped)
	}
	if text, isErr := m.call("add_mock", map[string]any{"host": "h", "path": "/x", "body": "x", "group": "nope"}); !isErr || !strings.Contains(text, "no group") {
		t.Errorf("an unknown group: %q", text)
	}
	var off struct{ Changed []map[string]any }
	m.ok("set_group_enabled", map[string]any{"group": "Launch fails", "enabled": false}, &off)
	if len(off.Changed) != 1 || off.Changed[0]["enabled"] != false {
		t.Errorf("set_group_enabled = %+v", off)
	}
	var withGroups struct{ Groups []map[string]any }
	m.ok("list_mocks", nil, &withGroups)
	if len(withGroups.Groups) != 1 || withGroups.Groups[0]["name"] != "Launch fails" {
		t.Errorf("list_mocks groups = %+v", withGroups.Groups)
	}
	m.ok("delete_mock", map[string]any{"id": grouped["id"]}, nil)

	// update_mock changes only what it is given.
	var upd map[string]any
	m.ok("update_mock", map[string]any{"id": "m1", "status": 418}, &upd)
	if upd["status"] != float64(418) || upd["label"] != "holdings" || upd["method"] != "GET" || upd["body_size"] != float64(len(body)) {
		t.Errorf("update_mock = %v", upd)
	}
	if text, isErr := m.call("update_mock", map[string]any{"id": "m9", "status": 500}); !isErr || !strings.Contains(text, "m9") {
		t.Errorf("update of an unknown mock = %q", text)
	}

	m.ok("set_mock_enabled", map[string]any{"id": "m1", "enabled": false}, &upd)
	if upd["enabled"] != false {
		t.Errorf("set_mock_enabled = %v", upd)
	}
	m.ok("delete_mock", map[string]any{"id": "m1"}, nil)
	m.ok("list_mocks", nil, &list)
	if len(list.Mocks) != 0 {
		t.Errorf("mock not deleted: %v", list)
	}

	// Watch entries are host names: a URL or a host with a path is refused, with the fix.
	if text, isErr := m.call("set_watch", map[string]any{"add": []string{"https://groww.in/stocks/user/holdings"}}); !isErr ||
		!strings.Contains(text, `"groww.in"`) || !strings.Contains(text, `"*.groww.in"`) {
		t.Errorf("URL as a watch entry = %q", text)
	}
	if _, isErr := m.call("set_watch", map[string]any{"add": []string{"groww.in/*"}}); !isErr {
		t.Error("groww.in/* was accepted")
	}
	var w struct {
		Watched []string `json:"watched_hosts"`
	}
	m.ok("set_watch", map[string]any{"add": []string{"Example.com", "*.example.com"}}, &w)
	if !slices.Equal(w.Watched, []string{"example.com", "*.example.com"}) {
		t.Errorf("watched = %v", w.Watched)
	}
	m.ok("set_watch", map[string]any{"remove": []string{"*.example.com"}}, &w)
	if !slices.Equal(w.Watched, []string{"example.com"}) {
		t.Errorf("after remove: %v", w.Watched)
	}

	// Every change above was recorded, newest first.
	var ch struct {
		Changes []struct{ What, By string } `json:"changes"`
	}
	m.ok("recent_changes", map[string]any{"limit": 3}, &ch)
	if len(ch.Changes) != 3 || !strings.Contains(ch.Changes[0].What, "watched hosts [example.com]") || ch.Changes[0].By == "dashboard" {
		t.Errorf("recent_changes = %+v", ch.Changes)
	}
}

func TestCutUTF8(t *testing.T) {
	for _, c := range []struct {
		in   string
		n    int
		want string
		cut  bool
	}{
		{"hello", 10, "hello", false},
		{"hello", 5, "hello", false},
		{"hello", 3, "hel", true},
		{"héllo", 2, "h", true}, // é is two bytes: not split
		{"héllo", 3, "hé", true},
	} {
		if got, cut := cutUTF8(c.in, c.n); got != c.want || cut != c.cut {
			t.Errorf("cutUTF8(%q, %d) = %q %v, want %q %v", c.in, c.n, got, cut, c.want, c.cut)
		}
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	for i := 0; i < 100; i++ {
		if cond() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("condition not met in time")
}
