package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Antimatterr/mockctl/internal/actions"
	"github.com/Antimatterr/mockctl/internal/client"
	"github.com/Antimatterr/mockctl/internal/hold"
	"github.com/Antimatterr/mockctl/internal/httpmsg"
)

func pendingCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "pending",
		Short: "List held (paused) flows",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			c, err := api()
			if err != nil {
				return err
			}
			var out struct {
				Pending []hold.Info `json:"pending"`
			}
			if err := c.Get("/api/pending", &out); err != nil {
				return err
			}
			if flagJSON {
				return printJSON(out)
			}
			if len(out.Pending) == 0 {
				fmt.Println("nothing held")
				return nil
			}
			t := newTable()
			fmt.Fprintln(t, "ID\tPHASE\tREQUEST\tRULE\tAUTO-RELEASE IN")
			for _, h := range out.Pending {
				line := h.Method + " " + h.URL
				if h.Phase == hold.Response {
					line = fmt.Sprintf("%d ← %s", h.Status, line)
				}
				fmt.Fprintf(t, "%s\t%s\t%s\t%s\t%s\n", h.ID, h.Phase, line, h.Rule, time.Until(h.Deadline).Round(time.Second))
			}
			return t.Flush()
		},
	}
}

func showCmd() *cobra.Command {
	var maxBody int
	c := &cobra.Command{
		Use:   "show <held-id>",
		Short: "Show a held flow (the message you can edit), e.g. `mock show 7`",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			c, err := api()
			if err != nil {
				return err
			}
			var d hold.Detail
			if err := c.Get("/api/pending/"+url.PathEscape(args[0]), &d); err != nil {
				return err
			}
			return printHeld(&d, maxBody)
		},
	}
	c.Flags().IntVar(&maxBody, "max-body", 64<<10, "truncate printed bodies to this many bytes (0 = no limit)")
	return c
}

func printHeld(d *hold.Detail, maxBody int) error {
	if flagJSON {
		return printJSON(d)
	}
	edited := ""
	if d.Edited {
		edited = ", edited"
	}
	fmt.Printf("%s: %s held by %s (flow %s%s, auto-release in %s)\n", d.ID, d.Phase, d.Rule, d.FlowID, edited, time.Until(d.Deadline).Round(time.Second))
	if d.Phase == hold.Response {
		fmt.Printf("for %s %s\n", d.Method, d.URL)
	}
	printMessage("held "+string(d.Phase)+" (editable)", d.Message, maxBody)
	short := strings.TrimLeft(strings.TrimPrefix(d.ID, "h-"), "0")
	fmt.Printf("\nnext: `mock edit %s ...`, `mock resume %s` or `mock kill %s`\n", short, short, short)
	return nil
}

func editCmd() *cobra.Command {
	var status int
	var method, rawURL, body, from string
	var setHeaders, rmHeaders, jsonSets, jsonRms []string
	c := &cobra.Command{
		Use:   "edit <held-id> [flags]",
		Short: "Edit a held request or response before it continues",
		Example: `  mock edit 7 --json-set 'resources[0].isHibernated=true' --json-set error=null
  mock edit 7 --status 503 --body '{"error":"maintenance"}'
  mock edit 7 --set-header 'X-Test: 1' --rm-header ETag
  mock show 7 --json > held.json   # edit held.json, then:
  mock edit 7 --from held.json`,
		Args: cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			c, err := api()
			if err != nil {
				return err
			}
			id := url.PathEscape(args[0])
			e := httpmsg.Edit{Status: status, Method: method, URL: rawURL, JSONRemove: jsonRms}
			if from != "" {
				if err := editFromFile(c, id, from, &e); err != nil {
					return err
				}
			}
			for _, h := range setHeaders {
				k, v, ok := splitHeader(h)
				if !ok {
					return fmt.Errorf("--set-header %q: use 'Name: value' or Name=value", h)
				}
				if e.SetHeaders == nil {
					e.SetHeaders = map[string]string{}
				}
				e.SetHeaders[k] = v
			}
			e.RemoveHeaders = append(e.RemoveHeaders, rmHeaders...)
			if body != "" {
				b, err := readArg(body)
				if err != nil {
					return err
				}
				e.Body = &b
			}
			for _, s := range jsonSets {
				path, val, ok := strings.Cut(s, "=")
				if !ok {
					return fmt.Errorf("--json-set %q: use path=value", s)
				}
				raw, err := actions.MarshalJSON(actions.ParseLooseValue(val), false)
				if err != nil {
					return err
				}
				e.JSONSet = append(e.JSONSet, httpmsg.JSONSetOp{Path: path, Value: raw})
			}
			var d hold.Detail
			if err := c.Post("/api/pending/"+id+"/edit", e, &d); err != nil {
				return err
			}
			if flagJSON {
				return printJSON(d)
			}
			m := d.Message
			line := fmt.Sprintf("%s %s", m.Method, m.URL)
			if d.Phase == hold.Response {
				line = fmt.Sprintf("status %d", m.Status)
			}
			fmt.Printf("%s edited: %s, %d headers, %d-byte body. `mock resume %s` to send it on.\n", d.ID, line, len(m.Headers), m.BodySize, args[0])
			return nil
		},
	}
	f := c.Flags()
	f.IntVar(&status, "status", 0, "response status (held responses)")
	f.StringVar(&method, "method", "", "request method (held requests)")
	f.StringVar(&rawURL, "url", "", "absolute request URL (held requests)")
	f.StringArrayVar(&setHeaders, "set-header", nil, "set a header: 'Name: value' (repeatable)")
	f.StringArrayVar(&rmHeaders, "rm-header", nil, "remove a header (repeatable)")
	f.StringArrayVar(&jsonSets, "json-set", nil, "set a JSON field: 'path=value'; value is JSON if it parses, else a string (repeatable)")
	f.StringArrayVar(&jsonRms, "json-rm", nil, "remove a JSON field or array element by path (repeatable)")
	f.StringVar(&body, "body", "", "replace the body: literal text, @file, or - for stdin")
	f.StringVar(&from, "from", "", "apply a whole message from a file in `mock show --json` format")
	return c
}

func splitHeader(s string) (string, string, bool) {
	if k, v, ok := strings.Cut(s, ":"); ok && !strings.Contains(k, "=") {
		return strings.TrimSpace(k), strings.TrimSpace(v), true
	}
	k, v, ok := strings.Cut(s, "=")
	return strings.TrimSpace(k), strings.TrimSpace(v), ok
}

func readArg(s string) (string, error) {
	switch {
	case s == "-":
		b, err := io.ReadAll(os.Stdin)
		return string(b), err
	case strings.HasPrefix(s, "@"):
		b, err := os.ReadFile(s[1:])
		return string(b), err
	}
	return s, nil
}

// editFromFile turns a `mock show --json` document (or just its message) into
// an Edit that makes the held message match the file.
func editFromFile(c *client.Client, id, file string, e *httpmsg.Edit) error {
	data, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	var doc struct {
		Message *httpmsg.Message `json:"message"`
	}
	var m httpmsg.Message
	if err := json.Unmarshal(data, &doc); err == nil && doc.Message != nil {
		m = *doc.Message
	} else if err := json.Unmarshal(data, &m); err != nil {
		return fmt.Errorf("%s: not a `mock show --json` document: %v", file, err)
	}
	var cur hold.Detail
	if err := c.Get("/api/pending/"+id, &cur); err != nil {
		return err
	}
	if cur.Phase == hold.Request {
		e.Method, e.URL = m.Method, m.URL
	} else {
		e.Status = m.Status
	}
	e.SetHeaders = map[string]string{}
	for k, vs := range m.Headers {
		e.SetHeaders[k] = strings.Join(vs, ", ")
	}
	for k := range cur.Message.Headers {
		if _, keep := m.Headers[k]; !keep {
			e.RemoveHeaders = append(e.RemoveHeaders, k)
		}
	}
	if m.BodyBase64 != "" {
		e.BodyBase64 = &m.BodyBase64
	} else {
		e.Body = &m.Body
	}
	return nil
}

func resumeCmd() *cobra.Command {
	var all bool
	c := &cobra.Command{
		Use:   "resume <held-id> | --all",
		Short: "Release a held flow (with any edits)",
		RunE: func(_ *cobra.Command, args []string) error {
			c, err := api()
			if err != nil {
				return err
			}
			if all {
				var out map[string]int
				if err := c.Post("/api/pending/resume-all", nil, &out); err != nil {
					return err
				}
				fmt.Printf("resumed %d\n", out["resumed"])
				return nil
			}
			if len(args) != 1 {
				return errors.New("give one held id, or --all")
			}
			return c.Post("/api/pending/"+url.PathEscape(args[0])+"/resume", nil, nil)
		},
	}
	c.Flags().BoolVar(&all, "all", false, "release everything that is held")
	return c
}

func killCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "kill <held-id>",
		Short: "Abort a held flow: the client sees a network failure",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			c, err := api()
			if err != nil {
				return err
			}
			return c.Post("/api/pending/"+url.PathEscape(args[0])+"/kill", nil, nil)
		},
	}
}

func waitCmd() *cobra.Command {
	var timeout time.Duration
	var rule string
	var maxBody int
	c := &cobra.Command{
		Use:   "wait [--timeout 2m] [--rule text]",
		Short: "Block until a flow is held, then show it (exit code 3 on timeout)",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			c, err := api()
			if err != nil {
				return err
			}
			q := url.Values{"timeout": {timeout.String()}, "rule": {rule}}
			var d hold.Detail
			err = c.Do(context.Background(), http.MethodGet, "/api/wait?"+q.Encode(), nil, &d)
			if errors.Is(err, client.ErrNoContent) {
				return exitError{code: 3, msg: fmt.Sprintf("nothing was held within %s", timeout)}
			}
			if err != nil {
				return err
			}
			return printHeld(&d, maxBody)
		},
	}
	c.Flags().DurationVar(&timeout, "timeout", 2*time.Minute, "how long to wait")
	c.Flags().StringVar(&rule, "rule", "", "only flows held by a rule whose key contains this text")
	c.Flags().IntVar(&maxBody, "max-body", 64<<10, "truncate printed bodies to this many bytes (0 = no limit)")
	return c
}
