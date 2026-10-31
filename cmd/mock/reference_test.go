package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// Every command and subcommand must appear in the `gomock` reference.
func TestReferenceListsEveryCommand(t *testing.T) {
	root := newRoot()
	var buf bytes.Buffer
	printReference(&buf, root)
	out := buf.String()

	var walk func(c *cobra.Command)
	n := 0
	walk = func(c *cobra.Command) {
		for _, sub := range c.Commands() {
			if !sub.IsAvailableCommand() {
				continue
			}
			n++
			if !strings.Contains(out, sub.CommandPath()) || !strings.Contains(out, sub.Short) {
				t.Errorf("reference is missing %q (%s)", sub.CommandPath(), sub.Short)
			}
			walk(sub)
		}
	}
	walk(root)
	if n < 25 {
		t.Errorf("only %d commands found; the tree looks incomplete", n)
	}
	for _, want := range []string{"QUICK START", "MOCKS", "TRAFFIC", "PAUSE & EDIT", "SETUP", "GLOBAL FLAGS", "e.g. mock mocks add"} {
		if !strings.Contains(out, want) {
			t.Errorf("reference is missing %q", want)
		}
	}
}
