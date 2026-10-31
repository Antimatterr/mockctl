package main

import (
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/Antimatterr/mockctl/internal/control"
)

func changesCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "changes",
		Short: "Recent changes made through mock's API, and which program made each one",
		Long: "Lists the last changes to mocks, settings and held flows, newest first, and who made\n" +
			"them: the dashboard, or the program that called the API and the programs that started\n" +
			"it (e.g. `mock ← zsh ← node`). Any program running as you can use the API, so check\n" +
			"here for changes you didn't make. The list starts empty whenever mock serve starts.",
		Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			c, err := api()
			if err != nil {
				return err
			}
			var out struct {
				Changes []control.Change `json:"changes"`
			}
			if err := c.Get("/api/changes", &out); err != nil {
				return err
			}
			if flagJSON {
				return printJSON(out.Changes)
			}
			if len(out.Changes) == 0 {
				fmt.Println("no changes since mock serve started")
				return nil
			}
			w := newTable()
			fmt.Fprintln(w, "TIME\tCHANGE\tBY")
			for _, ch := range out.Changes {
				fmt.Fprintf(w, "%s\t%s\t%s\n", ch.Time.Format(time.TimeOnly), ch.What, ch.By)
			}
			return w.Flush()
		},
	}
}
