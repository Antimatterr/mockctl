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

// fetchMocksAndGroups returns the mocks (in the order they act) and the groups.
func fetchMocksAndGroups() ([]uimocks.Mock, []uimocks.Group, error) {
	c, err := api()
	if err != nil {
		return nil, nil, err
	}
	var out struct {
		Mocks  []uimocks.Mock  `json:"mocks"`
		Groups []uimocks.Group `json:"groups"`
	}
	return out.Mocks, out.Groups, c.Get("/api/mocks", &out)
}

// findGroup finds a group by id or name (any case).
func findGroup(groups []uimocks.Group, idOrName string) (uimocks.Group, error) {
	for _, g := range groups {
		if g.ID == idOrName || strings.EqualFold(g.Name, idOrName) {
			return g, nil
		}
	}
	return uimocks.Group{}, fmt.Errorf("no group %q (see `mock groups`)", idOrName)
}

// groupID turns a --group value (a name or id; "" or "none" for no group) into an id.
func groupID(value string) (string, error) {
	if value == "" || strings.EqualFold(value, "none") {
		return "", nil
	}
	_, groups, err := fetchMocksAndGroups()
	if err != nil {
		return "", err
	}
	g, err := findGroup(groups, value)
	return g.ID, err
}

func groupsCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "groups",
		Short: "Groups of mocks, switched on and off together (list; add, rename, rm, on, off)",
		Long: "A group is a named set of mocks: a folder in the dashboard's Mocks panel. Mocks act in list order\n" +
			"(the first switched-on match answers): the groups in order, then the mocks in no group. Put a mock in a\n" +
			"group with `mock mocks move <id> <group>`, or drag it in the dashboard.",
		Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			list, groups, err := fetchMocksAndGroups()
			if err != nil {
				return err
			}
			if flagJSON {
				return printJSON(groups)
			}
			if len(groups) == 0 {
				fmt.Println("no groups yet: `mock groups add <name>`, or + Group in the dashboard")
				return nil
			}
			for _, g := range groups {
				on, n := 0, 0
				for _, m := range list {
					if m.Group == g.ID {
						n++
						if m.Enabled {
							on++
						}
					}
				}
				fmt.Printf("%-4s %s  (%d of %d on)\n", g.ID, g.Name, on, n)
			}
			return nil
		},
	}
	call := func(method, path string, body any, out any) error {
		cl, err := api()
		if err != nil {
			return err
		}
		return cl.Do(context.Background(), method, path, body, out)
	}
	resolve := func(idOrName string) (uimocks.Group, error) {
		_, groups, err := fetchMocksAndGroups()
		if err != nil {
			return uimocks.Group{}, err
		}
		return findGroup(groups, idOrName)
	}
	onOff := func(on bool) *cobra.Command {
		name := map[bool]string{true: "on", false: "off"}[on]
		return &cobra.Command{
			Use: name + " <group>", Short: "Switch every mock in a group " + name, Args: cobra.ExactArgs(1),
			RunE: func(_ *cobra.Command, args []string) error {
				g, err := resolve(args[0])
				if err != nil {
					return err
				}
				var out struct {
					Changed []uimocks.Mock `json:"changed"`
				}
				if err := call(http.MethodPost, "/api/groups/"+url.PathEscape(g.ID)+"/enabled", map[string]bool{"enabled": on}, &out); err != nil {
					return err
				}
				fmt.Printf("group %q %s (%d mocks switched)\n", g.Name, name, len(out.Changed))
				if on {
					warnShadowed(nil)
				}
				return nil
			},
		}
	}
	c.AddCommand(
		&cobra.Command{
			Use: "add <name>", Short: "Create an (empty) group", Args: cobra.ExactArgs(1),
			RunE: func(_ *cobra.Command, args []string) error {
				var g uimocks.Group
				if err := call(http.MethodPost, "/api/groups", map[string]string{"name": args[0]}, &g); err != nil {
					return err
				}
				fmt.Printf("added group %s %q: put mocks in with `mock mocks move <id> %s`\n", g.ID, g.Name, g.ID)
				return nil
			},
		},
		&cobra.Command{
			Use: "rename <group> <new name>", Short: "Rename a group", Args: cobra.ExactArgs(2),
			RunE: func(_ *cobra.Command, args []string) error {
				g, err := resolve(args[0])
				if err != nil {
					return err
				}
				if err := call(http.MethodPut, "/api/groups/"+url.PathEscape(g.ID), map[string]string{"name": args[1]}, &g); err != nil {
					return err
				}
				fmt.Printf("renamed %s to %q\n", g.ID, g.Name)
				return nil
			},
		},
		&cobra.Command{
			Use: "rm <group>", Short: "Delete a group; its mocks stay, in no group", Args: cobra.ExactArgs(1),
			RunE: func(_ *cobra.Command, args []string) error {
				g, err := resolve(args[0])
				if err != nil {
					return err
				}
				if err := call(http.MethodDelete, "/api/groups/"+url.PathEscape(g.ID), nil, nil); err != nil {
					return err
				}
				fmt.Printf("deleted group %q; its mocks are kept\n", g.Name)
				return nil
			},
		},
		onOff(true), onOff(false),
	)
	return c
}

// mockMoveCmd puts a mock into a group (at its end), or takes it out.
func mockMoveCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "move <id> <group|none>",
		Short:   "Put a mock into a group (or `none` to take it out); mocks act in list order",
		Example: "  mock mocks move m7 'Launch failures'\n  mock mocks move m7 none",
		Args:    cobra.ExactArgs(2),
		RunE: func(_ *cobra.Command, args []string) error {
			cur, err := findMock(args[0])
			if err != nil {
				return err
			}
			gid, err := groupID(args[1])
			if err != nil {
				return err
			}
			in := inputOf(cur)
			in.Group = &gid
			c, err := api()
			if err != nil {
				return err
			}
			var m uimocks.Mock
			if err := c.Do(context.Background(), http.MethodPut, "/api/mocks/"+url.PathEscape(cur.ID), in, &m); err != nil {
				return err
			}
			where := "out of its group"
			if gid != "" {
				where = "into group " + args[1]
			}
			fmt.Printf("moved %s %s\n", m.ID, where)
			warnShadowed([]string{m.ID})
			return nil
		},
	}
}

// inputOf is a mock as an update that changes nothing.
func inputOf(m uimocks.Mock) uimocks.Input {
	on := m.Enabled
	return uimocks.Input{
		Enabled: &on, Kind: m.Kind, Label: m.Label, Method: m.Method, Host: m.Host, Path: m.Path,
		Status: m.Status, Headers: m.Headers, RemoveHeaders: m.RemoveHeaders, Body: m.Body, Phase: m.Phase,
	}
}

// warnShadowed says which mocks can't act because an earlier one matches
// their requests first: those in ids (or all, for nil), and those they shadow.
func warnShadowed(ids []string) {
	list, err := fetchMocks()
	if err != nil {
		return
	}
	for _, m := range list {
		if m.ShadowedBy == "" {
			continue
		}
		if ids == nil || containsStr(ids, m.ID) || containsStr(ids, m.ShadowedBy) {
			fmt.Printf("⚠ %s never acts: %s matches the same requests first (`mock mocks use %s` switches that off)\n", nameOf(list, m.ID), nameOf(list, m.ShadowedBy), m.ID)
		}
	}
}

func containsStr(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
