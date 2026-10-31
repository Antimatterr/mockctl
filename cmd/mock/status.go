package main

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/Antimatterr/mockctl/internal/client"
	"github.com/Antimatterr/mockctl/internal/control"
	"github.com/Antimatterr/mockctl/internal/plumbing"
)

func statusCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show whether the proxy is running, mocks, held flows and setup health",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			var st control.Status
			c, apiErr := api() // no token file means serve isn't running
			if errors.Is(apiErr, client.ErrRemote) {
				return apiErr // not "not running": we refused to contact it
			}
			if apiErr == nil {
				apiErr = c.Get("/api/status", &st)
			}
			if flagJSON {
				if apiErr != nil {
					return apiErr
				}
				return printJSON(st)
			}
			if apiErr != nil {
				fmt.Println("mock serve: NOT RUNNING")
				fmt.Println("  ", apiErr)
				for _, w := range portWarnings() {
					fmt.Println("   ⚠", w)
				}
			} else {
				fmt.Printf("mock serve %s: running since %s\n", st.Version, st.StartedAt.Format(time.Kitchen))
				fmt.Printf("  proxy      %s   (upstream: %s)\n", st.ProxyAddr, orDirect(st.Upstream))
				fmt.Printf("  dashboard  http://%s\n", st.ControlAddr)
				if st.PortsHeldBy != "" {
					fmt.Printf("  ports      %s\n", portsHeldText(st.PortsHeldBy))
				}
				if where := caKeyText(); where != "" {
					fmt.Printf("  signing CA %s (%s)\n", st.CA, where)
				} else {
					fmt.Printf("  signing CA %s\n", st.CA)
				}
				fmt.Printf("  mode       %s  (details: `mock mode`)\n", orText(st.Mode, "not chosen (run `mock setup`)"))
				fmt.Printf("  mocks      %d on (of %d)\n", st.MocksEnabled, st.MocksTotal)
				fmt.Printf("  watching   %s\n", orNone(strings.Join(st.Watching, ", ")))
				fmt.Printf("  held       %d\n", st.Pending)
				for _, r := range st.Refused {
					what := "still decrypted (it has a mock)"
					if r.PassedThrough {
						what = "now passed through untouched"
					}
					fmt.Printf("  ⚠ refused  %s: a client refused mock's certificate %d× (%s); %s\n", r.Host, r.Count, r.Reason, what)
				}
				fmt.Printf("  flows      %d since start\n", st.Flows)
			}
			fmt.Printf("  macOS      sends HTTPS to %s, plain HTTP %s\n", orText(plumbing.SystemHTTPSProxy(), "no proxy (direct)"),
				orText(prefixed("to ", plumbing.SystemHTTPProxy()), "direct"))
			fmt.Printf("  agent      %s\n", map[bool]string{true: "loaded (" + plumbing.AgentLabel + ")", false: "not installed (run `mock setup agent`)"}[plumbing.AgentLoaded()])
			if cs, err := plumbing.ReadCharles(plumbing.CharlesConfigPath()); err == nil {
				fmt.Printf("  charles    %s\n", cs.Describe("127.0.0.1", 8899))
			}
			if apiErr != nil {
				return exitError{code: 1}
			}
			return nil
		},
	}
}

func orNone(s string) string {
	if s == "" {
		return "(none)"
	}
	return s
}

func newTable() *tabwriter.Writer { return tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0) }

// prefixed returns prefix+s, or "" when s is empty.
func prefixed(prefix, s string) string {
	if s == "" {
		return ""
	}
	return prefix + s
}
