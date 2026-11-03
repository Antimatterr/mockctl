package main

// `mock mcp`: an MCP server on stdin/stdout, so Claude Code (or any MCP
// client) can drive mock with typed tools instead of shell commands.
//
// It is one more client of the control API, like every other subcommand: it
// opens no port, reads the API token per call (so a restarted mock serve is
// picked up), and only talks to this Mac. Changes it makes show in
// `mock changes` as made by "mock ← claude".
//
// Deliberately missing: anything that changes macOS (the system proxy,
// certificate trust, mode, the LaunchAgent), keeping credentials in the log,
// and dashboard sign-in links. Those stay with the user in a terminal.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/Antimatterr/mockctl/internal/client"
	"github.com/Antimatterr/mockctl/internal/control"
	"github.com/Antimatterr/mockctl/internal/flowlog"
	"github.com/Antimatterr/mockctl/internal/hold"
	"github.com/Antimatterr/mockctl/internal/httpmsg"
	"github.com/Antimatterr/mockctl/internal/settings"
	"github.com/Antimatterr/mockctl/internal/uimocks"
)

func mcpCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "mcp",
		Short: "Run an MCP server on stdin/stdout, so Claude Code can use mock directly",
		Long: "Runs an MCP server on stdin/stdout for Claude Code and other MCP clients. It is a client\n" +
			"of mock serve, like the CLI: it opens no port. Add it to Claude Code once:\n\n" +
			"  claude mcp add --scope user mock -- \"$(command -v mock)\" mcp\n\n" +
			"Its tools read traffic, manage mocks and edit held flows. Changing macOS settings\n" +
			"(the system proxy, trust, mode) is left to you, in a terminal.",
		Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			if term.IsTerminal(int(os.Stdin.Fd())) {
				// Started by hand: say why nothing happens. (stderr, so an MCP client never sees it.)
				fmt.Fprintln(os.Stderr, "mock mcp is an MCP server: it waits for an MCP client (such as Claude Code) on stdin and prints nothing here.\n"+
					"Claude Code starts it itself once added:  claude mcp add --scope user mock -- \"$(command -v mock)\" mcp\n"+
					"Press Ctrl+C to quit.")
			}
			return newMCPServer().Run(ctx, &mcp.StdioTransport{})
		},
	}
}

const mcpInstructions = `mock is an HTTP mocking proxy on this Mac. Hosts that have a mock, and watched hosts, are decrypted and logged; all other traffic passes through untouched.

- Return a made-up response: add_mock (kind "response"). The real server is not called.
- Change outgoing requests: add_mock (kind "request").
- Change one request or response in flight: add_mock (kind "pause"), then wait_for_held while the user triggers the call, inspect it with get_held, change it with edit_held, and send it on with resume_held (or kill_held to simulate a network failure). Switch the pause mock off afterwards: held flows block the app until released or auto-released.
- See what happened: list_flows (mocked_only for flows a mock changed), then get_flow.
- Only watched or mocked hosts show in traffic: set_watch adds host names (e.g. example.com and *.example.com).

The user sees the same mocks and traffic in the dashboard. Ask the user before deleting or switching off mocks they made. Cookie and authorization values are hidden in captured traffic. Changing macOS settings (system proxy, certificate trust, mode) is not available here: the user does that with the mock CLI.`

func newMCPServer() *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "mockctl", Title: "mock", Version: version}, &mcp.ServerOptions{Instructions: mcpInstructions})

	// ---------- read only ----------
	addTool(s, "status", "Is mock serve running, which hosts are watched, how many mocks and held flows there are, and hosts whose apps refused mock's certificate.", readOnly,
		func(ctx context.Context, c *client.Client, _ struct{}) (any, error) {
			var st control.Status
			if err := c.Do(ctx, http.MethodGet, "/api/status", nil, &st); err != nil {
				return nil, err
			}
			var set settingsView
			if err := c.Do(ctx, http.MethodGet, "/api/settings", nil, &set); err != nil {
				return nil, err
			}
			return map[string]any{
				"version": st.Version, "mode": st.Mode, "proxy": st.ProxyAddr, "dashboard": "http://" + st.ControlAddr,
				"watched_hosts": set.Watch, "watching_in_effect": st.Watching, "credentials_hidden": !set.KeepCredentials,
				"mocks_total": st.MocksTotal, "mocks_enabled": st.MocksEnabled, "held": st.Pending, "flows_seen": st.Flows,
				"refused_certificate": st.Refused, "started_at": st.StartedAt,
			}, nil
		})

	addTool(s, "list_flows", "Recent traffic (the log keeps the last 500 flows), oldest first. Use get_flow for headers and bodies.", readOnly,
		func(ctx context.Context, c *client.Client, in listFlowsArgs) (any, error) {
			limit := in.Limit
			if limit <= 0 {
				limit = 50
			}
			var out struct {
				Flows   []flowlog.Summary `json:"flows"`
				LastSeq int64             `json:"last_seq"`
			}
			if err := c.Do(ctx, http.MethodGet, fmt.Sprintf("/api/flows?since=%d&limit=500", in.SinceSeq), nil, &out); err != nil {
				return nil, err
			}
			var flows []flowLine
			for _, f := range out.Flows {
				if in.keep(f) {
					flows = append(flows, newFlowLine(f))
				}
			}
			if len(flows) > limit {
				flows = flows[len(flows)-limit:]
			}
			return map[string]any{"flows": flows, "last_seq": out.LastSeq}, nil
		})

	addTool(s, "get_flow", "One logged flow: request, response, and the originals if a mock or an edit changed them. Bodies are cut to max_body bytes.", readOnly,
		func(ctx context.Context, c *client.Client, in getFlowArgs) (any, error) {
			var d flowlog.Detail
			if err := c.Do(ctx, http.MethodGet, "/api/flows/"+url.PathEscape(in.ID), nil, &d); err != nil {
				return nil, err
			}
			n := bodyLimit(in.MaxBody)
			return flowOut{
				Summary: d.Summary, Request: cutMessage(d.Request, n), Response: cutMessage(d.Response, n),
				OriginalRequest: cutMessage(d.OriginalRequest, n), OriginalResponse: cutMessage(d.OriginalResponse, n),
			}, nil
		})

	addTool(s, "list_mocks", "Every mock, in the order they act, without bodies (use get_mock for one with its body), and the groups. The first switched-on response (or pause) mock that matches a request acts; shadowed_by names an earlier one that matches all of a mock's requests, so that mock never acts. Groups come first, in order, then the mocks in no group.", readOnly,
		func(ctx context.Context, c *client.Client, _ struct{}) (any, error) {
			var out struct {
				Mocks  []uimocks.Mock  `json:"mocks"`
				Groups []uimocks.Group `json:"groups"`
			}
			if err := c.Do(ctx, http.MethodGet, "/api/mocks", nil, &out); err != nil {
				return nil, err
			}
			lines := make([]mockLine, 0, len(out.Mocks))
			for _, m := range out.Mocks {
				lines = append(lines, withoutBody(m))
			}
			return map[string]any{"mocks": lines, "groups": out.Groups}, nil
		})

	addTool(s, "set_group_enabled", "Switch every mock in a group on or off (a group is a set of mocks, e.g. one scenario). Ask the user before switching off mocks they made.", idempotent,
		func(ctx context.Context, c *client.Client, in groupEnabledArgs) (any, error) {
			id, err := mcpGroupID(ctx, c, in.Group)
			if err != nil || id == "" {
				return nil, cmpOr(err, fmt.Errorf("give a group name or id"))
			}
			var out struct {
				Changed []uimocks.Mock `json:"changed"`
			}
			if err := c.Do(ctx, http.MethodPost, "/api/groups/"+url.PathEscape(id)+"/enabled", map[string]bool{"enabled": in.Enabled}, &out); err != nil {
				return nil, err
			}
			lines := make([]mockLine, 0, len(out.Changed))
			for _, m := range out.Changed {
				lines = append(lines, withoutBody(m))
			}
			return map[string]any{"changed": lines}, nil
		})

	addTool(s, "get_mock", "One mock, including its body (cut to max_body bytes).", readOnly,
		func(ctx context.Context, c *client.Client, in getMockArgs) (any, error) {
			m, err := mcpMock(ctx, c, in.ID)
			if err != nil {
				return nil, err
			}
			out := mockOut{Mock: m}
			if m.Body != nil {
				b, cut := cutUTF8(*m.Body, bodyLimit(in.MaxBody))
				out.Body, out.BodyCut = &b, cut
			}
			return out, nil
		})

	addTool(s, "list_held", "Flows held by a pause mock and waiting for edit_held, resume_held or kill_held.", readOnly,
		func(ctx context.Context, c *client.Client, _ struct{}) (any, error) {
			var out struct {
				Pending []hold.Info `json:"pending"`
			}
			if err := c.Do(ctx, http.MethodGet, "/api/pending", nil, &out); err != nil {
				return nil, err
			}
			return map[string]any{"held": out.Pending}, nil
		})

	addTool(s, "get_held", "One held flow: the message you can edit (and the request, for a held response).", readOnly,
		func(ctx context.Context, c *client.Client, in getHeldArgs) (any, error) {
			var d hold.Detail
			if err := c.Do(ctx, http.MethodGet, "/api/pending/"+url.PathEscape(in.ID), nil, &d); err != nil {
				return nil, err
			}
			return newHeldOut(&d, bodyLimit(in.MaxBody)), nil
		})

	addTool(s, "recent_changes", "Recent changes to mock (mocks, settings, held flows), newest first, and which program made each.", readOnly,
		func(ctx context.Context, c *client.Client, in changesArgs) (any, error) {
			var out struct {
				Changes []control.Change `json:"changes"`
			}
			if err := c.Do(ctx, http.MethodGet, "/api/changes", nil, &out); err != nil {
				return nil, err
			}
			limit := in.Limit
			if limit <= 0 {
				limit = 20
			}
			if len(out.Changes) > limit {
				out.Changes = out.Changes[:limit]
			}
			return out, nil
		})

	// ---------- changes ----------
	addTool(s, "add_mock", "Add a mock. kind response: answer matching requests with this response (the server is not called). kind request: change matching outgoing requests. kind pause: hold matching flows for edit_held.", additive,
		func(ctx context.Context, c *client.Client, in addMockArgs) (any, error) {
			input := in.input()
			if in.Group != "" {
				id, err := mcpGroupID(ctx, c, in.Group)
				if err != nil {
					return nil, err
				}
				input.Group = &id
			}
			var m uimocks.Mock
			if err := c.Do(ctx, http.MethodPost, "/api/mocks", input, &m); err != nil {
				return nil, err
			}
			return withoutBody(m), nil
		})

	addTool(s, "update_mock", "Change a mock. Only the fields you give change; the mock's hit count starts again.", destructive,
		func(ctx context.Context, c *client.Client, in updateMockArgs) (any, error) {
			cur, err := mcpMock(ctx, c, in.ID)
			if err != nil {
				return nil, err
			}
			input := in.apply(cur)
			if in.Group != nil {
				id, err := mcpGroupID(ctx, c, *in.Group)
				if err != nil {
					return nil, err
				}
				input.Group = &id
			}
			var m uimocks.Mock
			if err := c.Do(ctx, http.MethodPut, "/api/mocks/"+url.PathEscape(in.ID), input, &m); err != nil {
				return nil, err
			}
			return withoutBody(m), nil
		})

	addTool(s, "set_mock_enabled", "Switch a mock on or off. Ask the user before switching off a mock they made.", idempotent,
		func(ctx context.Context, c *client.Client, in setEnabledArgs) (any, error) {
			var m uimocks.Mock
			if err := c.Do(ctx, http.MethodPost, "/api/mocks/"+url.PathEscape(in.ID)+"/enabled", map[string]bool{"enabled": in.Enabled}, &m); err != nil {
				return nil, err
			}
			return withoutBody(m), nil
		})

	addTool(s, "delete_mock", "Delete a mock. Ask the user before deleting a mock they made.", destructive,
		func(ctx context.Context, c *client.Client, in getMockArgs) (any, error) {
			if err := c.Do(ctx, http.MethodDelete, "/api/mocks/"+url.PathEscape(in.ID), nil, nil); err != nil {
				return nil, err
			}
			return map[string]any{"deleted": in.ID}, nil
		})

	addTool(s, "wait_for_held", "Wait until a pause mock holds a flow (the oldest held one, or the next to arrive), then return it like get_held. Ask the user to trigger the call in their app.", readOnly,
		func(ctx context.Context, c *client.Client, in waitArgs) (any, error) {
			timeout := 2 * time.Minute
			if in.Timeout != "" {
				d, err := time.ParseDuration(in.Timeout)
				if err != nil || d <= 0 {
					return nil, fmt.Errorf("timeout %q: use a duration like 90s or 5m", in.Timeout)
				}
				timeout = min(d, maxWait)
			}
			q := url.Values{"timeout": {timeout.String()}, "rule": {in.Rule}}
			var d hold.Detail
			err := c.Do(ctx, http.MethodGet, "/api/wait?"+q.Encode(), nil, &d)
			if errors.Is(err, client.ErrNoContent) {
				return map[string]any{"timed_out": true, "waited": timeout.String()}, nil
			}
			if err != nil {
				return nil, err
			}
			return newHeldOut(&d, bodyLimit(in.MaxBody)), nil
		})

	addTool(s, "edit_held", "Change a held request or response before it continues. Applied in this order: method/url/status, headers, body, JSON changes. Returns the edited message.", destructive,
		func(ctx context.Context, c *client.Client, in editArgs) (any, error) {
			e, err := in.edit()
			if err != nil {
				return nil, err
			}
			var d hold.Detail
			if err := c.Do(ctx, http.MethodPost, "/api/pending/"+url.PathEscape(in.ID)+"/edit", e, &d); err != nil {
				return nil, err
			}
			return newHeldOut(&d, defaultMaxBody), nil
		})

	addTool(s, "resume_held", "Send a held flow on, with any edits. all=true releases everything held.", additive,
		func(ctx context.Context, c *client.Client, in resumeArgs) (any, error) {
			if in.All {
				var out map[string]int
				if err := c.Do(ctx, http.MethodPost, "/api/pending/resume-all", struct{}{}, &out); err != nil {
					return nil, err
				}
				return out, nil
			}
			if in.ID == "" {
				return nil, errors.New("give id, or all=true")
			}
			if err := c.Do(ctx, http.MethodPost, "/api/pending/"+url.PathEscape(in.ID)+"/resume", struct{}{}, nil); err != nil {
				return nil, err
			}
			return map[string]any{"resumed": in.ID}, nil
		})

	addTool(s, "kill_held", "Abort a held flow: the app sees a network failure.", destructive,
		func(ctx context.Context, c *client.Client, in getHeldArgs) (any, error) {
			if err := c.Do(ctx, http.MethodPost, "/api/pending/"+url.PathEscape(in.ID)+"/kill", struct{}{}, nil); err != nil {
				return nil, err
			}
			return map[string]any{"killed": in.ID}, nil
		})

	addTool(s, "pin_flow", "Pin or unpin a flow. Pinned flows stay through clear_traffic and are never pushed out of the log by new traffic (until mock serve stops), e.g. to compare a request before and after a change. At most 50.", idempotent,
		func(ctx context.Context, c *client.Client, in pinArgs) (any, error) {
			var f flowlog.Summary
			if err := c.Do(ctx, http.MethodPost, "/api/flows/"+url.PathEscape(in.ID)+"/pin", map[string]bool{"pinned": in.Pinned}, &f); err != nil {
				return nil, err
			}
			return newFlowLine(f), nil
		})

	addTool(s, "clear_traffic", "Delete the captured traffic from mock's log, for the dashboard and the CLI too (pinned flows and requests still in progress stay). Ask the user first: they may be looking at it.", destructive,
		func(ctx context.Context, c *client.Client, _ struct{}) (any, error) {
			var out map[string]int
			if err := c.Do(ctx, http.MethodDelete, "/api/flows", nil, &out); err != nil {
				return nil, err
			}
			return out, nil
		})

	addTool(s, "set_watch", "Add or remove watched hosts. Watched hosts are decrypted and logged even without a mock, so their traffic shows in list_flows. Entries are host names or globs, not URLs: example.com, *.example.com.", idempotent,
		func(ctx context.Context, c *client.Client, in watchArgs) (any, error) {
			add, rm := settings.CleanHosts(in.Add), settings.CleanHosts(in.Remove)
			for _, h := range add {
				if err := checkWatchEntry(h); err != nil {
					return nil, err
				}
			}
			var cur settingsView
			if err := c.Do(ctx, http.MethodGet, "/api/settings", nil, &cur); err != nil {
				return nil, err
			}
			watch := slices.DeleteFunc(append(cur.Watch, add...), func(h string) bool { return slices.Contains(rm, h) })
			if err := c.Do(ctx, http.MethodPut, "/api/settings", map[string]any{"watch": watch}, &cur); err != nil {
				return nil, err
			}
			return map[string]any{"watched_hosts": cur.Watch}, nil
		})

	return s
}

// ---------- plumbing ----------

func addTool[In any](s *mcp.Server, name, desc string, ann mcp.ToolAnnotations, fn func(context.Context, *client.Client, In) (any, error)) {
	mcp.AddTool(s, &mcp.Tool{Name: name, Description: desc, Annotations: &ann},
		func(ctx context.Context, _ *mcp.CallToolRequest, in In) (*mcp.CallToolResult, any, error) {
			c, err := api() // per call: mock serve writes a new token each time it starts
			if err != nil {
				return nil, nil, err
			}
			v, err := fn(ctx, c, in)
			if err != nil {
				return nil, nil, err
			}
			var b bytes.Buffer
			enc := json.NewEncoder(&b)
			enc.SetEscapeHTML(false)
			if err := enc.Encode(v); err != nil {
				return nil, nil, err
			}
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: strings.TrimSpace(b.String())}}}, nil, nil
		})
}

// Hints for the client (e.g. which tools may run without asking). None reach
// beyond mock itself, so OpenWorldHint is false.
var (
	readOnly    = mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: new(false)}
	additive    = mcp.ToolAnnotations{DestructiveHint: new(false), OpenWorldHint: new(false)}
	idempotent  = mcp.ToolAnnotations{DestructiveHint: new(false), IdempotentHint: true, OpenWorldHint: new(false)}
	destructive = mcp.ToolAnnotations{DestructiveHint: new(true), OpenWorldHint: new(false)}
)

const (
	defaultMaxBody = 16 << 10
	maxMaxBody     = 1 << 20
	maxWait        = 10 * time.Minute
)

func bodyLimit(n int) int {
	switch {
	case n <= 0:
		return defaultMaxBody
	case n > maxMaxBody:
		return maxMaxBody
	}
	return n
}

// cutUTF8 shortens s to at most n bytes without splitting a character.
func cutUTF8(s string, n int) (string, bool) {
	if len(s) <= n {
		return s, false
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n], true
}

// message is a captured message whose body may have been shortened.
type message struct {
	*httpmsg.Message
	BodyCut bool `json:"body_cut,omitempty"` // only the start of the body is shown; ask again with a larger max_body
}

func cutMessage(m *httpmsg.Message, limit int) *message {
	if m == nil {
		return nil
	}
	c := *m
	out := &message{Message: &c}
	c.Body, out.BodyCut = cutUTF8(c.Body, limit)
	if len(c.BodyBase64) > limit { // half a base64 body is no use
		c.BodyBase64, out.BodyCut = "", true
	}
	return out
}

type flowOut struct {
	flowlog.Summary
	Request          *message `json:"request"`
	Response         *message `json:"response"`
	OriginalRequest  *message `json:"original_request,omitempty"`
	OriginalResponse *message `json:"original_response,omitempty"`
}

type heldOut struct {
	hold.Info
	Message *message `json:"message"`
	Request *message `json:"request,omitempty"`
}

func newHeldOut(d *hold.Detail, limit int) heldOut {
	return heldOut{Info: d.Info, Message: cutMessage(d.Message, limit), Request: cutMessage(d.Request, limit)}
}

// flowLine is a FlowSummary without the fields the URL already says.
type flowLine struct {
	ID          string   `json:"id"`
	Seq         int64    `json:"seq"`
	Time        string   `json:"time"`
	Method      string   `json:"method"`
	URL         string   `json:"url"`
	Status      int      `json:"status,omitempty"`
	MS          int64    `json:"ms,omitempty"`
	Actions     []string `json:"actions,omitempty"`
	Rules       []string `json:"rules,omitempty"`
	State       string   `json:"state,omitempty"` // omitted once done
	Pinned      bool     `json:"pinned,omitempty"`
	ContentType string   `json:"content_type,omitempty"`
	Error       string   `json:"error,omitempty"`
}

func newFlowLine(f flowlog.Summary) flowLine {
	l := flowLine{
		ID: f.ID, Seq: f.Seq, Time: f.Start.Local().Format("15:04:05.000"), Method: f.Method, URL: f.URL, Status: f.Status,
		MS: f.DurationMS, Actions: f.Actions, Rules: f.Rules, ContentType: f.ContentType, Error: f.Error, Pinned: f.Pinned,
	}
	if f.State != "done" {
		l.State = f.State
	}
	return l
}

// mockLine is a mock without its body.
type mockLine struct {
	uimocks.Mock
	Body     *string `json:"body,omitempty"` // hides Mock.Body
	BodySize int     `json:"body_size"`
}

type mockOut struct {
	uimocks.Mock
	Body    *string `json:"body"` // replaces Mock.Body: possibly cut
	BodyCut bool    `json:"body_cut,omitempty"`
}

func withoutBody(m uimocks.Mock) mockLine {
	l := mockLine{Mock: m}
	if m.Body != nil {
		l.BodySize = len(*m.Body)
	}
	return l
}

func mcpMocks(ctx context.Context, c *client.Client) ([]uimocks.Mock, error) {
	var out struct {
		Mocks []uimocks.Mock `json:"mocks"`
	}
	return out.Mocks, c.Do(ctx, http.MethodGet, "/api/mocks", nil, &out)
}

func mcpMock(ctx context.Context, c *client.Client, id string) (uimocks.Mock, error) {
	list, err := mcpMocks(ctx, c)
	if err != nil {
		return uimocks.Mock{}, err
	}
	for _, m := range list {
		if m.ID == id {
			return m, nil
		}
	}
	return uimocks.Mock{}, fmt.Errorf("no mock %q (list_mocks shows them)", id)
}

// checkWatchEntry rejects what can never match a host name: a URL, or a host
// with a path such as example.com/*.
func checkWatchEntry(h string) error {
	if strings.Contains(h, "/") {
		host := h
		if _, rest, ok := strings.Cut(host, "://"); ok {
			host = rest
		}
		host, _, _ = strings.Cut(host, "/")
		return fmt.Errorf("%q is not a host name: watched entries match host names only, so use %q (and %q for its subdomains)", h, host, "*."+strings.TrimPrefix(host, "*."))
	}
	return nil
}

// ---------- tool inputs ----------

type listFlowsArgs struct {
	Host       string `json:"host,omitempty" jsonschema:"only flows whose host contains this text"`
	Path       string `json:"path,omitempty" jsonschema:"only flows whose path contains this text"`
	Method     string `json:"method,omitempty" jsonschema:"only this HTTP method"`
	Status     int    `json:"status,omitempty" jsonschema:"only this response status"`
	MockedOnly bool   `json:"mocked_only,omitempty" jsonschema:"only flows a mock matched"`
	PinnedOnly bool   `json:"pinned_only,omitempty" jsonschema:"only pinned flows"`
	Rule       string `json:"rule,omitempty" jsonschema:"only flows matched by a mock whose key contains this text, e.g. ui/m3"`
	SinceSeq   int64  `json:"since_seq,omitempty" jsonschema:"only flows after this seq (last_seq of an earlier call gives just the new ones)"`
	Limit      int    `json:"limit,omitempty" jsonschema:"at most this many of the newest matching flows (default 50)"`
}

func (a listFlowsArgs) keep(f flowlog.Summary) bool {
	contains := func(s, sub string) bool { return strings.Contains(strings.ToLower(s), strings.ToLower(sub)) }
	switch {
	case a.Host != "" && !contains(f.Host, a.Host),
		a.Path != "" && !contains(f.Path, a.Path),
		a.Method != "" && !strings.EqualFold(f.Method, a.Method),
		a.Status != 0 && f.Status != a.Status,
		a.MockedOnly && len(f.Rules) == 0,
		a.PinnedOnly && !f.Pinned,
		a.Rule != "" && !contains(strings.Join(f.Rules, " "), a.Rule):
		return false
	}
	return true
}

type pinArgs struct {
	ID     string `json:"id" jsonschema:"flow id from list_flows, e.g. f-000042 or 42"`
	Pinned bool   `json:"pinned" jsonschema:"true to pin, false to unpin"`
}

type getFlowArgs struct {
	ID      string `json:"id" jsonschema:"flow id from list_flows, e.g. f-000042 or 42"`
	MaxBody int    `json:"max_body,omitempty" jsonschema:"cut each body to this many bytes (default 16384, at most 1048576)"`
}

type getMockArgs struct {
	ID      string `json:"id" jsonschema:"mock id, e.g. m3"`
	MaxBody int    `json:"max_body,omitempty" jsonschema:"cut the body to this many bytes (default 16384, at most 1048576)"`
}

type getHeldArgs struct {
	ID      string `json:"id" jsonschema:"held id, e.g. h-000007 or 7"`
	MaxBody int    `json:"max_body,omitempty" jsonschema:"cut each body to this many bytes (default 16384, at most 1048576)"`
}

type changesArgs struct {
	Limit int `json:"limit,omitempty" jsonschema:"at most this many (default 20)"`
}

type addMockArgs struct {
	Kind          string            `json:"kind,omitempty" jsonschema:"response (default), request or pause"`
	Label         string            `json:"label,omitempty" jsonschema:"display name shown in the dashboard"`
	Method        string            `json:"method,omitempty" jsonschema:"HTTP method to match; empty matches any"`
	Host          string            `json:"host" jsonschema:"host glob, e.g. api.example.com or *.example.com"`
	Path          string            `json:"path" jsonschema:"path glob starting with /: * matches within one segment and ** across segments; case-insensitive; the query string is ignored"`
	Status        int               `json:"status,omitempty" jsonschema:"kind response: the status to return (default 200)"`
	Headers       map[string]string `json:"headers,omitempty" jsonschema:"kind response: headers to return; kind request: headers to set on the request"`
	RemoveHeaders []string          `json:"remove_headers,omitempty" jsonschema:"kind request: headers to remove from the request"`
	Body          *string           `json:"body,omitempty" jsonschema:"kind response: the body to return; kind request: a replacement request body"`
	Phase         string            `json:"phase,omitempty" jsonschema:"kind pause: request (default), response or both"`
	Enabled       *bool             `json:"enabled,omitempty" jsonschema:"switched on (default true)"`
	Group         string            `json:"group,omitempty" jsonschema:"the group to put it in, by name or id (list_mocks shows them)"`
}

func (a addMockArgs) input() uimocks.Input {
	return uimocks.Input{
		Enabled: a.Enabled, Kind: a.Kind, Label: a.Label, Method: a.Method, Host: a.Host, Path: a.Path,
		Status: a.Status, Headers: a.Headers, RemoveHeaders: a.RemoveHeaders, Body: a.Body, Phase: a.Phase,
	}
}

type updateMockArgs struct {
	ID            string            `json:"id" jsonschema:"mock id, e.g. m3"`
	Kind          *string           `json:"kind,omitempty" jsonschema:"response, request or pause"`
	Label         *string           `json:"label,omitempty"`
	Method        *string           `json:"method,omitempty" jsonschema:"empty matches any method"`
	Host          *string           `json:"host,omitempty"`
	Path          *string           `json:"path,omitempty"`
	Status        *int              `json:"status,omitempty"`
	Headers       map[string]string `json:"headers,omitempty" jsonschema:"replaces all of the mock's headers"`
	RemoveHeaders []string          `json:"remove_headers,omitempty" jsonschema:"replaces the mock's list"`
	Body          *string           `json:"body,omitempty"`
	Phase         *string           `json:"phase,omitempty"`
	Enabled       *bool             `json:"enabled,omitempty"`
	Group         *string           `json:"group,omitempty" jsonschema:"move it to this group (name or id; empty string for none), at its end"`
}

func (a updateMockArgs) apply(m uimocks.Mock) uimocks.Input {
	in := uimocks.Input{
		Enabled: &m.Enabled, Kind: m.Kind, Label: m.Label, Method: m.Method, Host: m.Host, Path: m.Path,
		Status: m.Status, Headers: m.Headers, RemoveHeaders: m.RemoveHeaders, Body: m.Body, Phase: m.Phase,
	}
	set := func(dst *string, v *string) {
		if v != nil {
			*dst = *v
		}
	}
	set(&in.Kind, a.Kind)
	set(&in.Label, a.Label)
	set(&in.Method, a.Method)
	set(&in.Host, a.Host)
	set(&in.Path, a.Path)
	set(&in.Phase, a.Phase)
	if a.Status != nil {
		in.Status = *a.Status
	}
	if a.Headers != nil {
		in.Headers = a.Headers
	}
	if a.RemoveHeaders != nil {
		in.RemoveHeaders = a.RemoveHeaders
	}
	if a.Body != nil {
		in.Body = a.Body
	}
	if a.Enabled != nil {
		in.Enabled = a.Enabled
	}
	return in
}

type groupEnabledArgs struct {
	Group   string `json:"group" jsonschema:"group name or id"`
	Enabled bool   `json:"enabled"`
}

// mcpGroupID turns a group name or id into an id ("" stays "": no group).
func mcpGroupID(ctx context.Context, c *client.Client, nameOrID string) (string, error) {
	if nameOrID == "" {
		return "", nil
	}
	var out struct {
		Groups []uimocks.Group `json:"groups"`
	}
	if err := c.Do(ctx, http.MethodGet, "/api/mocks", nil, &out); err != nil {
		return "", err
	}
	for _, g := range out.Groups {
		if g.ID == nameOrID || strings.EqualFold(g.Name, nameOrID) {
			return g.ID, nil
		}
	}
	return "", fmt.Errorf("no group %q (list_mocks lists the groups)", nameOrID)
}

func cmpOr(err, fallback error) error {
	if err != nil {
		return err
	}
	return fallback
}

type setEnabledArgs struct {
	ID      string `json:"id" jsonschema:"mock id, e.g. m3"`
	Enabled bool   `json:"enabled"`
}

type waitArgs struct {
	Timeout string `json:"timeout,omitempty" jsonschema:"how long to wait, e.g. 90s or 5m (default 2m, at most 10m)"`
	Rule    string `json:"rule,omitempty" jsonschema:"only flows held by a mock whose key contains this text, e.g. ui/m4"`
	MaxBody int    `json:"max_body,omitempty" jsonschema:"cut each body to this many bytes (default 16384, at most 1048576)"`
}

type jsonSet struct {
	Path  string `json:"path" jsonschema:"JSON path with dots and [n] for array items, [*] for every item, e.g. items[0].status"`
	Value any    `json:"value" jsonschema:"any JSON value"`
}

type editArgs struct {
	ID            string            `json:"id" jsonschema:"held id, e.g. h-000007 or 7"`
	Method        string            `json:"method,omitempty" jsonschema:"held requests: new method"`
	URL           string            `json:"url,omitempty" jsonschema:"held requests: new absolute URL"`
	Status        int               `json:"status,omitempty" jsonschema:"held responses: new status"`
	SetHeaders    map[string]string `json:"set_headers,omitempty"`
	RemoveHeaders []string          `json:"remove_headers,omitempty"`
	Body          *string           `json:"body,omitempty" jsonschema:"replaces the whole body"`
	JSONSet       []jsonSet         `json:"json_set,omitempty" jsonschema:"set fields in a JSON body"`
	JSONRemove    []string          `json:"json_remove,omitempty" jsonschema:"remove fields or array items from a JSON body, by path"`
}

func (a editArgs) edit() (*httpmsg.Edit, error) {
	e := &httpmsg.Edit{
		Method: a.Method, URL: a.URL, Status: a.Status, SetHeaders: a.SetHeaders,
		RemoveHeaders: a.RemoveHeaders, Body: a.Body, JSONRemove: a.JSONRemove,
	}
	for _, op := range a.JSONSet {
		raw, err := json.Marshal(op.Value)
		if err != nil {
			return nil, fmt.Errorf("json_set %s: %v", op.Path, err)
		}
		e.JSONSet = append(e.JSONSet, httpmsg.JSONSetOp{Path: op.Path, Value: raw})
	}
	return e, nil
}

type resumeArgs struct {
	ID  string `json:"id,omitempty" jsonschema:"held id, e.g. h-000007 or 7"`
	All bool   `json:"all,omitempty" jsonschema:"release every held flow"`
}

type watchArgs struct {
	Add    []string `json:"add,omitempty" jsonschema:"host names or globs to watch, e.g. example.com and *.example.com"`
	Remove []string `json:"remove,omitempty" jsonschema:"entries to stop watching, exactly as listed by status"`
}
