package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Antimatterr/mockctl/internal/client"
	"github.com/Antimatterr/mockctl/internal/flowlog"
	"github.com/Antimatterr/mockctl/internal/hold"
	"github.com/Antimatterr/mockctl/internal/httpmsg"
)

func logCmd() *cobra.Command {
	var follow, matched, clearLog, pinned bool
	var rule string
	var limit int
	c := &cobra.Command{
		Use:   "log",
		Short: "Show recent traffic for watched and mocked hosts (-f to follow)",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			c, err := api()
			if err != nil {
				return err
			}
			if clearLog {
				var out struct {
					Cleared int `json:"cleared"`
				}
				if err := c.Do(context.Background(), http.MethodDelete, "/api/flows", nil, &out); err != nil {
					return err
				}
				fmt.Printf("cleared %d flows from the traffic log (pinned ones and requests still in progress stay)\n", out.Cleared)
				return nil
			}
			keep := func(f flowlog.Summary) bool {
				if pinned && !f.Pinned {
					return false
				}
				if matched && len(f.Rules) == 0 {
					return false
				}
				return rule == "" || strings.Contains(strings.Join(f.Rules, " "), rule)
			}
			var out struct {
				Flows []flowlog.Summary `json:"flows"`
			}
			if err := c.Get(fmt.Sprintf("/api/flows?limit=%d", limit), &out); err != nil {
				return err
			}
			for _, f := range out.Flows {
				if keep(f) {
					printFlowLine(f)
				}
			}
			if !follow {
				return nil
			}
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
			defer stop()
			return c.Stream(ctx, func(ev client.Event) {
				switch ev.Type {
				case "flow":
					var f flowlog.Summary
					if json.Unmarshal(ev.Data, &f) == nil && f.State == "done" && keep(f) {
						printFlowLine(f)
					}
				case "held":
					var h hold.Info
					if json.Unmarshal(ev.Data, &h) == nil && !h.Edited {
						fmt.Printf("%s  %-8s HELD (%s) %s %s by %s, `mock show %s`\n",
							h.Since.Format("15:04:05.000"), h.ID, h.Phase, h.Method, h.URL, h.Rule, strings.TrimLeft(strings.TrimPrefix(h.ID, "h-"), "0"))
					}
				}
			})
		},
	}
	c.Flags().BoolVarP(&follow, "follow", "f", false, "keep printing new flows")
	c.Flags().BoolVarP(&matched, "matched", "m", false, "only flows that matched a mock")
	c.Flags().StringVar(&rule, "rule", "", "only flows whose mock key (ui/<id>) contains this text")
	c.Flags().IntVarP(&limit, "limit", "n", 40, "how many recent flows to show first")
	c.Flags().BoolVar(&pinned, "pinned", false, "only pinned flows (`mock pin`)")
	c.Flags().BoolVar(&clearLog, "clear", false, "delete the captured traffic from mock's log (also empties the dashboard's Traffic)")
	return c
}

func printFlowLine(f flowlog.Summary) {
	if flagJSON {
		b, _ := json.Marshal(f)
		fmt.Println(string(b))
		return
	}
	status := "---"
	if f.Status != 0 {
		status = fmt.Sprint(f.Status)
	}
	extra := ""
	if len(f.Rules) > 0 {
		extra = "  [" + strings.Join(f.Rules, ", ") + "]"
	}
	if f.Error != "" {
		extra += "  ! " + f.Error
	}
	pin := " "
	if f.Pinned {
		pin = "📌"
	}
	fmt.Printf("%s %s %-8s %-6s %s %-22s %s%s\n", f.Start.Format("15:04:05.000"), pin, f.ID, f.Method, status,
		strings.Join(f.Actions, ","), f.URL, extra)
}

// pinCmd is `mock pin` and `mock unpin`: pinned flows stay through
// `mock log --clear` (and the dashboard's Clear) and are never pushed out of
// the log by new traffic, until mock serve stops.
func pinCmd(on bool) *cobra.Command {
	var all bool
	c := &cobra.Command{
		Use:     "pin <flow-id>...",
		Short:   "Keep flows through Clear and new traffic (e.g. to compare before and after a change)",
		Example: "  mock pin 42\n  mock log --pinned",
		RunE: func(_ *cobra.Command, ids []string) error {
			c, err := api()
			if err != nil {
				return err
			}
			if all {
				var out struct {
					Flows []flowlog.Summary `json:"flows"`
				}
				if err := c.Get("/api/flows", &out); err != nil {
					return err
				}
				for _, f := range out.Flows {
					if f.Pinned {
						ids = append(ids, f.ID)
					}
				}
				if len(ids) == 0 {
					fmt.Println("nothing is pinned")
					return nil
				}
			}
			if len(ids) == 0 {
				return errors.New("give flow ids (from `mock log`)")
			}
			for _, id := range ids {
				var f flowlog.Summary
				if err := c.Post("/api/flows/"+url.PathEscape(id)+"/pin", map[string]bool{"pinned": on}, &f); err != nil {
					return err
				}
				printFlowLine(f)
			}
			return nil
		},
	}
	if !on {
		c.Use = "unpin <flow-id>... | --all"
		c.Short = "Stop keeping pinned flows: the next Clear deletes them"
		c.Example = "  mock unpin 42\n  mock unpin --all"
		c.Flags().BoolVar(&all, "all", false, "unpin every pinned flow")
	}
	return c
}

func flowCmd() *cobra.Command {
	var maxBody int
	c := &cobra.Command{
		Use:   "flow <id>",
		Short: "Show one logged flow: request, response and what changed",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			c, err := api()
			if err != nil {
				return err
			}
			var d flowlog.Detail
			if err := c.Get("/api/flows/"+url.PathEscape(args[0]), &d); err != nil {
				return err
			}
			if flagJSON {
				return printJSON(d)
			}
			fmt.Printf("%s %s → %d  [%s]  %dms\n", d.Method, d.URL, d.Status, strings.Join(d.Actions, ","), d.DurationMS)
			if len(d.Rules) > 0 {
				fmt.Println("rules:", strings.Join(d.Rules, ", "))
			}
			if d.Error != "" {
				fmt.Println("error:", d.Error)
			}
			printMessage("request", d.Request, maxBody)
			if d.OriginalRequest != nil {
				printMessage("original request (before rewrite/edit)", d.OriginalRequest, maxBody)
			}
			printMessage("response", d.Response, maxBody)
			if d.OriginalResponse != nil {
				printMessage("original response (before rewrite/edit)", d.OriginalResponse, maxBody)
			}
			return nil
		},
	}
	c.Flags().IntVar(&maxBody, "max-body", 64<<10, "truncate printed bodies to this many bytes (0 = no limit)")
	return c
}

func printMessage(title string, m *httpmsg.Message, maxBody int) {
	fmt.Printf("\n── %s ──\n", title)
	if m == nil {
		fmt.Println("(none)")
		return
	}
	if m.Method != "" {
		fmt.Printf("%s %s\n", m.Method, m.URL)
	}
	if m.Status != 0 {
		fmt.Printf("status %d\n", m.Status)
	}
	keys := make([]string, 0, len(m.Headers))
	for k := range m.Headers {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		for _, v := range m.Headers[k] {
			fmt.Printf("%s: %s\n", k, v)
		}
	}
	body := m.Body
	if m.BodyBase64 != "" {
		raw, _ := base64.StdEncoding.DecodeString(m.BodyBase64)
		fmt.Printf("\n(binary or still-encoded body, %d bytes)\n", len(raw))
		return
	}
	if body == "" {
		return
	}
	fmt.Println()
	if maxBody > 0 && len(body) > maxBody {
		fmt.Println(body[:maxBody])
		fmt.Printf("… (%d more bytes; use --max-body 0)\n", len(body)-maxBody)
	} else {
		fmt.Println(body)
	}
	if m.Truncated {
		fmt.Printf("(body truncated in the log; full size %d bytes)\n", m.BodySize)
	}
}
