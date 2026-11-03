// Command mock is mockctl: an HTTP mocking proxy and its CLI.
//
// `mock serve` runs the proxy and the control API; every other subcommand
// talks to that API. Run `mock --help` for the command list.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/spf13/cobra"

	"github.com/Antimatterr/mockctl/internal/client"
)

// version is set at build time (-ldflags "-X main.version=v0.2.0").
var version = "dev"

// defaultRoot can be baked in at build time (-ldflags "-X main.defaultRoot=…");
// otherwise mockctl keeps its data in ~/.mockctl.
var defaultRoot string

var (
	flagRoot           string
	flagAPI            string
	flagAllowRemoteAPI bool
	flagJSON           bool
)

// Where mock serve listens by default; the LaunchAgent has launchd hold these ports.
const (
	defaultProxyAddr   = "127.0.0.1:8899"
	defaultControlAddr = "127.0.0.1:8890"
	defaultAPI         = "http://" + defaultControlAddr
)

func main() {
	root := newRoot()
	// Installed as a second name for the same binary: `gomock` on its own
	// prints the reference of every command.
	if filepath.Base(os.Args[0]) == "gomock" && len(os.Args) == 1 {
		printReference(os.Stdout, root)
		return
	}
	if err := root.Execute(); err != nil {
		var ex exitError
		if errors.As(err, &ex) {
			if ex.msg != "" {
				fmt.Fprintln(os.Stderr, ex.msg)
			}
			os.Exit(ex.code)
		}
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func newRoot() *cobra.Command {
	root := &cobra.Command{
		Use:           "mock",
		Short:         "HTTP mocking proxy: paste mock responses, change requests, pause & edit in flight",
		Long:          "mockctl: HTTP mocking proxy: paste mock responses, change requests, pause & edit in flight.\n\nRun `gomock` to see every command and subcommand with its description.",
		Version:       version,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.PersistentFlags().StringVar(&flagRoot, "root", "", "mockctl directory holding state/ (env MOCKCTL_ROOT)")
	root.PersistentFlags().StringVar(&flagAPI, "api", defaultAPI, "control API address on this Mac (env MOCKCTL_API)")
	// Deliberately a flag only: a project's .env file or CI config must not be able to turn it on.
	root.PersistentFlags().BoolVar(&flagAllowRemoteAPI, "allow-remote-api", false, "let --api/MOCKCTL_API point at another machine, which then receives your API token")
	root.PersistentFlags().BoolVar(&flagJSON, "json", false, "print raw JSON")

	root.AddGroup(&cobra.Group{ID: "scen", Title: "Mocks:"}, &cobra.Group{ID: "traffic", Title: "Traffic:"},
		&cobra.Group{ID: "held", Title: "Pause & edit:"}, &cobra.Group{ID: "setup", Title: "Setup:"})
	add := func(group string, cmds ...*cobra.Command) {
		for _, c := range cmds {
			c.GroupID = group
			root.AddCommand(c)
		}
	}
	add("scen", statusCmd(), mocksCmd(), groupsCmd())
	add("traffic", logCmd(), flowCmd(), pinCmd(true), pinCmd(false), watchCmd(), changesCmd())
	add("held", pendingCmd(), showCmd(), editCmd(), resumeCmd(), killCmd(), waitCmd())
	add("setup", setupCmd(), modeCmd(), serveCmd(), restartCmd(), openCmd(), mcpCmd())
	return root
}

// exitError ends the program with a specific exit code.
type exitError struct {
	code int
	msg  string
}

func (e exitError) Error() string { return e.msg }

// rootDir is where mockctl keeps its data (state/: mocks, settings, CA,
// logs). Default: ~/.mockctl. An older install that kept its data elsewhere
// is used until `mock setup agent` moves it.
func rootDir() string {
	switch {
	case flagRoot != "":
		return abs(flagRoot)
	case os.Getenv("MOCKCTL_ROOT") != "":
		return abs(os.Getenv("MOCKCTL_ROOT"))
	case defaultRoot != "":
		return defaultRoot
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".mockctl")
}

func abs(p string) string {
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		home, _ := os.UserHomeDir()
		p = filepath.Join(home, rest)
	}
	a, err := filepath.Abs(p)
	if err != nil {
		return p
	}
	return a
}

// apiBase returns the control API address and what set it.
func apiBase() (base, from string) {
	if v := os.Getenv("MOCKCTL_API"); v != "" && flagAPI == defaultAPI {
		return v, "MOCKCTL_API"
	}
	return flagAPI, "--api"
}

var warnRemote sync.Once

func api() (*client.Client, error) {
	base, from := apiBase()
	c, err := client.New(rootDir(), base, flagAllowRemoteAPI)
	if errors.Is(err, client.ErrRemote) {
		return nil, fmt.Errorf("refusing to send your API token to %s (set by %s): %w.\n"+
			"Use 127.0.0.1, localhost or ::1, or add --allow-remote-api if you really mean that machine", base, from, err)
	}
	if err == nil && flagAllowRemoteAPI {
		if u, _ := url.Parse(base); !client.IsLoopback(u.Hostname()) {
			warnRemote.Do(func() { fmt.Fprintf(os.Stderr, "warning: sending your API token to %s (another machine)\n", base) })
		}
	}
	return c, err
}

func printJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}
