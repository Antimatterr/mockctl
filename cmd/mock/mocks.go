package main

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Antimatterr/mockctl/internal/uimocks"
)

func mocksCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "mocks",
		Short: "Mocks: pasted responses, request changes and pauses (list; add, update, on, off, rm, show)",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			list, groups, err := fetchMocksAndGroups()
			if err != nil {
				return err
			}
			if flagJSON {
				return printJSON(list)
			}
			if len(list) == 0 && len(groups) == 0 {
				fmt.Println("no dashboard mocks yet: `mock mocks add --host … --path … --body …` or use the dashboard")
			}
			// In the order they act: each group's mocks, then the ones in no group.
			indent := ""
			heading := func(title string) {
				fmt.Println(title)
				indent = "  "
			}
			for _, g := range groups {
				heading(fmt.Sprintf("▾ %s (%s)", g.Name, g.ID))
				for _, m := range list {
					if m.Group == g.ID {
						printMockLine(list, m, indent)
					}
				}
			}
			if len(groups) > 0 {
				heading("not in a group")
			}
			for _, m := range list {
				if m.Group == "" {
					printMockLine(list, m, indent)
				}
			}
			return nil
		},
	}
	c.AddCommand(mockAddCmd(false), mockAddCmd(true), mockShowCmd(),
		mockToggleCmd("on", true), mockToggleCmd("off", false), mockUseCmd(), mockMoveCmd(), mockRmCmd())
	return c
}

func printMockLine(list []uimocks.Mock, m uimocks.Mock, indent string) {
	mark := "○"
	if m.Enabled {
		mark = "●"
	}
	fmt.Printf("%s%s %-4s %s  (hits %d)\n", indent, mark, m.ID, describeMock(m), m.Hits)
	if m.ShadowedBy != "" {
		fmt.Printf("%s       ⚠ never acts: %s matches these requests first (`mock mocks use %s` switches it off)\n", indent, nameOf(list, m.ShadowedBy), m.ID)
	}
}

// nameOf is "m6 (V1)": a mock's id and label, for notes.
func nameOf(list []uimocks.Mock, id string) string {
	for _, m := range list {
		if m.ID == id && m.Label != "" {
			return fmt.Sprintf("%s (%s)", id, m.Label)
		}
	}
	return id
}

// mockUseCmd switches a mock on, and off every mock in front of it that
// matches the same requests: the way to pick V2 over V1.
func mockUseCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "use <id>",
		Short:   "Switch a mock on, and off the mocks that would answer its requests before it (pick V2 over V1)",
		Example: "  mock mocks use m7",
		Args:    cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			c, err := api()
			if err != nil {
				return err
			}
			var m uimocks.Mock
			for i := 0; i < 10; i++ {
				m = uimocks.Mock{} // a fresh value: a reply without shadowed_by must not keep the last one
				if err := c.Post("/api/mocks/"+url.PathEscape(args[0])+"/enabled", map[string]bool{"enabled": true}, &m); err != nil {
					return err
				}
				if m.ShadowedBy == "" {
					break
				}
				var off uimocks.Mock
				if err := c.Post("/api/mocks/"+url.PathEscape(m.ShadowedBy)+"/enabled", map[string]bool{"enabled": false}, &off); err != nil {
					return err
				}
				fmt.Printf("OFF %s: %s\n", off.ID, describeMock(off))
			}
			fmt.Printf("ON  %s: %s\n", m.ID, describeMock(m))
			return nil
		},
	}
}

func describeMock(m uimocks.Mock) string {
	method := m.Method
	if method == "" {
		method = "ANY"
	}
	what := fmt.Sprintf("→ %d response", m.Status)
	switch m.Kind {
	case uimocks.KindRequest:
		what = "→ request edited"
	case uimocks.KindPause:
		what = "→ pause " + m.Phase
	}
	s := fmt.Sprintf("%s %s%s %s", method, m.Host, m.Path, what)
	if m.Label != "" {
		s = m.Label + ": " + s
	}
	return s
}

func fetchMocks() ([]uimocks.Mock, error) {
	c, err := api()
	if err != nil {
		return nil, err
	}
	var out struct {
		Mocks []uimocks.Mock `json:"mocks"`
	}
	return out.Mocks, c.Get("/api/mocks", &out)
}

func mockAddCmd(update bool) *cobra.Command {
	var in uimocks.Input
	var headers, rmHeaders []string
	var body, group string
	var off bool
	c := &cobra.Command{
		Use:   "add --host <glob> --path <glob> [--body <text|@file|->]",
		Short: "Add a mock: a response to return, a request change (--kind request) or a pause (--kind pause)",
		Example: `  mock mocks add --method POST --host api.example.com --path /api/items --body @items.json
  mock mocks add --host '*.example.com' --path /api/machines --status 503 --body '{"error":"down"}'
  mock mocks add --kind request --method POST --host '*.example.com' --path /api/machines/shutdown --body '{"force":true}'
  mock mocks add --kind pause --phase response --host '*.example.com' --path '/api/downloads/*'`,
		Args: cobra.NoArgs,
	}
	if update {
		c.Use = "update <id> [flags]"
		c.Short = "Change some fields of a mock (only the flags you pass)"
		c.Example = "  mock mocks update m3 --status 500\n  mock mocks update m3 --body @new.json"
		c.Args = cobra.ExactArgs(1)
	}
	c.RunE = func(cmd *cobra.Command, args []string) error {
		cl, err := api()
		if err != nil {
			return err
		}
		set := cmd.Flags().Changed
		if update {
			cur, err := findMock(args[0])
			if err != nil {
				return err
			}
			if !set("kind") {
				in.Kind = cur.Kind
			}
			if !set("label") {
				in.Label = cur.Label
			}
			if !set("method") {
				in.Method = cur.Method
			}
			if !set("host") {
				in.Host = cur.Host
			}
			if !set("path") {
				in.Path = cur.Path
			}
			if !set("status") {
				in.Status = cur.Status
			}
			if !set("phase") {
				in.Phase = cur.Phase
			}
			in.Headers, in.RemoveHeaders, in.Body = cur.Headers, cur.RemoveHeaders, cur.Body
		}
		if set("header") {
			in.Headers = map[string]string{}
			for _, h := range headers {
				k, v, ok := splitHeader(h)
				if !ok {
					return fmt.Errorf("--header %q: use 'Name: value'", h)
				}
				in.Headers[k] = v
			}
		}
		if set("rm-header") {
			in.RemoveHeaders = rmHeaders
		}
		if set("body") {
			b, err := readArg(body)
			if err != nil {
				return err
			}
			in.Body = &b
		}
		if set("off") {
			on := !off
			in.Enabled = &on
		}
		if set("group") {
			gid, err := groupID(group)
			if err != nil {
				return err
			}
			in.Group = &gid
		}
		var m uimocks.Mock
		if update {
			err = cl.Do(context.Background(), http.MethodPut, "/api/mocks/"+url.PathEscape(args[0]), in, &m)
		} else {
			err = cl.Post("/api/mocks", in, &m)
		}
		if err != nil {
			return err
		}
		if flagJSON {
			return printJSON(m)
		}
		verb := "added"
		if update {
			verb = "updated"
		}
		fmt.Printf("%s %s: %s\n", verb, m.ID, describeMock(m))
		return nil
	}
	f := c.Flags()
	f.StringVar(&in.Kind, "kind", "response", "response (return this), request (change the outgoing request) or pause (hold it for `mock edit`)")
	f.StringVar(&in.Phase, "phase", "", "pause mocks: request, response or both (default request)")
	f.StringVar(&in.Label, "label", "", "display name")
	f.StringVar(&in.Method, "method", "", "HTTP method (default: any)")
	f.StringVar(&in.Host, "host", "", "host glob, e.g. api.example.com or '*.example.com'")
	f.StringVar(&in.Path, "path", "", "path glob: * within a segment, ** across segments")
	f.IntVar(&in.Status, "status", 0, "response status (default 200)")
	f.StringArrayVar(&headers, "header", nil, "header 'Name: value' (repeatable): sent back (response) or set (request)")
	f.StringArrayVar(&rmHeaders, "rm-header", nil, "request header to remove (repeatable; request mocks)")
	f.StringVar(&body, "body", "", "body: literal text, @file, or - for stdin")
	f.BoolVar(&off, "off", false, "save it switched off")
	f.StringVar(&group, "group", "", "the group to put it in (a name or id; `none` takes it out)")
	return c
}

func findMock(id string) (uimocks.Mock, error) {
	list, err := fetchMocks()
	if err != nil {
		return uimocks.Mock{}, err
	}
	for _, m := range list {
		if m.ID == id {
			return m, nil
		}
	}
	return uimocks.Mock{}, fmt.Errorf("no mock %s (see `mock mocks`)", id)
}

func mockShowCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "show <id>",
		Short: "Print a mock as JSON",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			m, err := findMock(args[0])
			if err != nil {
				return err
			}
			return printJSON(m)
		},
	}
}

func mockToggleCmd(name string, on bool) *cobra.Command {
	return &cobra.Command{
		Use:   name + " <id>...",
		Short: "Switch mocks " + name,
		Args:  cobra.MinimumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			c, err := api()
			if err != nil {
				return err
			}
			for _, id := range args {
				var m uimocks.Mock
				if err := c.Post("/api/mocks/"+url.PathEscape(id)+"/enabled", map[string]bool{"enabled": on}, &m); err != nil {
					return err
				}
				fmt.Printf("%s %s: %s\n", strings.ToUpper(name), m.ID, describeMock(m))
			}
			if on {
				warnShadowed(args) // one just switched on can't act, or stops another acting
			}
			return nil
		},
	}
}

func mockRmCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "rm <id>...",
		Short: "Delete mocks",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			c, err := api()
			if err != nil {
				return err
			}
			for _, id := range args {
				if err := c.Do(context.Background(), http.MethodDelete, "/api/mocks/"+url.PathEscape(id), nil, nil); err != nil {
					return err
				}
				fmt.Println("deleted", id)
			}
			return nil
		},
	}
}
