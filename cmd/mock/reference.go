package main

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// printReference writes every command and subcommand with its description,
// grouped like `mock --help`. It is what `gomock` prints, and it is built
// from the command tree so it never goes stale.
func printReference(w io.Writer, root *cobra.Command) {
	fmt.Fprintf(w, "mockctl %s: %s\n\n", version, root.Short)
	fmt.Fprintln(w, "Every command starts with `mock`; `gomock <command>` works the same.")
	fmt.Fprintln(w, "Add --help to any command for all its flags, e.g. `mock mocks add --help`.")

	fmt.Fprintln(w, "\nQUICK START")
	for _, q := range [][2]string{
		{"mock setup", "choose Charles or standalone mode and set everything up"},
		{"mock open", `open the dashboard: click a request, switch on "Mock this", paste, Save`},
		{"mock mocks", "list your mocks (`mock mocks add …` creates one from the terminal)"},
		{"mock mode", "check that the current mode works, with the fix for anything that does not"},
	} {
		fmt.Fprintf(w, "  %-12s %s\n", q[0], q[1])
	}

	for _, g := range root.Groups() {
		fmt.Fprintf(w, "\n%s\n", strings.ToUpper(strings.TrimSuffix(g.Title, ":")))
		for _, c := range root.Commands() {
			if c.GroupID == g.ID {
				writeCommand(w, c, 1)
			}
		}
	}

	fmt.Fprintln(w, "\nGLOBAL FLAGS (work with every command)")
	root.PersistentFlags().VisitAll(func(f *pflag.Flag) {
		fmt.Fprintf(w, "  --%-6s %s\n", f.Name, f.Usage)
	})
}

func writeCommand(w io.Writer, c *cobra.Command, depth int) {
	if !c.IsAvailableCommand() {
		return
	}
	indent := strings.Repeat("  ", depth)
	line := c.CommandPath()
	if _, args, ok := strings.Cut(c.Use, " "); ok {
		line += " " + args
	}
	fmt.Fprintf(w, "%s%s\n%s    %s\n", indent, line, indent, c.Short)
	if c.Example != "" {
		prefix := "e.g. "
		for _, ex := range strings.Split(strings.TrimSpace(c.Example), "\n") {
			fmt.Fprintf(w, "%s    %s%s\n", indent, prefix, strings.TrimSpace(ex))
			prefix = "     "
		}
	}
	for _, sub := range c.Commands() {
		writeCommand(w, sub, depth+1)
	}
}
