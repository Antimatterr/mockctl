package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Antimatterr/mockctl/internal/control"
	"github.com/Antimatterr/mockctl/internal/plumbing"
	"github.com/Antimatterr/mockctl/internal/settings"
)

// Hosts suggested for the Traffic panel when nothing better is known.

var stdin = bufio.NewReader(os.Stdin)

func prompt(q, def string) string {
	fmt.Printf("%s [%s]: ", q, def)
	line, _ := stdin.ReadString('\n')
	if line = strings.TrimSpace(line); line == "" {
		return def
	}
	return line
}

func statePath(name string) string { return filepath.Join(rootDir(), "state", name) }

func askMode() string {
	def := "2"
	if _, err := os.Stat(plumbing.CharlesConfigPath()); err == nil {
		def = "1"
	}
	fmt.Println("How should mock receive traffic?")
	fmt.Println("  1) Behind Charles: Charles stays your proxy and viewer, and forwards to mock")
	fmt.Println("  2) Standalone: macOS sends traffic straight to mock; Charles is not needed")
	if ans := prompt("Choose 1 or 2", def); ans == "1" || strings.EqualFold(ans, settings.ModeCharles) {
		return settings.ModeCharles
	}
	return settings.ModeStandalone
}

type step struct {
	title string
	run   func() error
}

// runMode runs every step of a mode (each is skipped when already done) and
// records the mode.
func runMode(mode string, yes, interactive bool) error {
	var steps []step
	switch mode {
	case settings.ModeStandalone:
		steps = []step{
			{"Background service", ensureServe},
			{"Trust mock's certificate", ensureTrusted},
			{"Hosts to show in Traffic", func() error { return ensureWatch(yes || !interactive) }},
			{"Point macOS at mock", func() error { return proxyOn(plumbing.WebDefault) }},
		}
	case settings.ModeCharles:
		steps = []step{
			{"Background service", ensureServe},
			{"Charles forwards to mock", func() error { return ensureCharlesChain(yes) }},
			{"Point macOS at Charles", proxyToCharles},
		}
	default:
		return fmt.Errorf("mode must be %q or %q", settings.ModeCharles, settings.ModeStandalone)
	}
	fmt.Printf("Setting up %s mode\n", mode)
	for i, st := range steps {
		fmt.Printf("\n[%d/%d] %s\n", i+1, len(steps), st.title)
		if err := st.run(); err != nil {
			return fmt.Errorf("%s: %v\nFix that and run `mock mode %s` again; finished steps are skipped", st.title, err, mode)
		}
	}
	if err := putSettings(map[string]any{"mode": mode}, nil); err != nil {
		return err
	}
	fmt.Printf("\nDone: mock runs in %s mode. Open the dashboard with `mock open`.\n", mode)
	if mode == settings.ModeStandalone {
		fmt.Println("Switch with `mock mode charles`, or undo the proxy change with `mock setup proxy --off`.")
	} else {
		fmt.Println("Switch with `mock mode standalone`.")
	}
	return nil
}

func serveStatus() (control.Status, bool) {
	var st control.Status
	c, err := api()
	if err != nil {
		return st, false
	}
	return st, c.Get("/api/status", &st) == nil
}

func ensureServe() error {
	if st, ok := serveStatus(); ok {
		fmt.Printf("  mock serve is already running (proxy %s)\n", st.ProxyAddr)
		return nil
	}
	return installAgent("")
}

// mockProxy returns the address mock's proxy listens on.
func mockProxy() (string, int) {
	addr := defaultProxyAddr
	if st, ok := serveStatus(); ok && st.ProxyAddr != "" {
		addr = st.ProxyAddr
	}
	host, port, _ := net.SplitHostPort(addr)
	p, _ := strconv.Atoi(port)
	return host, p
}

func ensureTrusted() error {
	ca, err := loadCACert(statePath("ca.pem"))
	if err != nil {
		return fmt.Errorf("%v (it is created when mock serve first starts)", err)
	}
	name := ca.Leaf.Subject.CommonName
	if plumbing.CATrusted(ca.Leaf) {
		fmt.Printf("  %q is already trusted\n", name)
		return nil
	}
	certPath := statePath("ca-cert.pem")
	if err := plumbing.WriteCACert(ca.Leaf, certPath); err != nil {
		return err
	}
	fmt.Printf("  macOS will ask for your password to trust %q.\n  It signs the certificates mock shows for watched and mocked hosts.\n", name)
	if err := plumbing.TrustCA(certPath); err != nil {
		return err
	}
	if !plumbing.CATrusted(ca.Leaf) {
		return fmt.Errorf("macOS still does not trust %q", name)
	}
	fmt.Printf("  trusted. Firefox keeps its own list: import %s there if you use Firefox.\n", certPath)
	return nil
}

type settingsView struct {
	settings.Config
	CharlesHosts []string `json:"charles_hosts"`
}

func getSettings() (settingsView, error) {
	var v settingsView
	c, err := api()
	if err != nil {
		return v, err
	}
	return v, c.Get("/api/settings", &v)
}

func putSettings(body map[string]any, out *settingsView) error {
	c, err := api()
	if err != nil {
		return err
	}
	if out == nil {
		out = &settingsView{}
	}
	return c.Do(context.Background(), http.MethodPut, "/api/settings", body, out)
}

// ensureWatch asks which extra hosts to decrypt. Hosts with a mock are always
// decrypted; nothing else is unless the user lists it, because whatever is
// decrypted (sign-in pages included) is readable in mock's log.
func ensureWatch(acceptDefault bool) error {
	cur, err := getSettings()
	if err != nil {
		return err
	}
	list := cur.Watch
	if !acceptDefault {
		fmt.Println("  Hosts with a mock are always decrypted; other traffic passes through untouched.")
		fmt.Println("  To also see a host's traffic in the dashboard without mocking it, list it here")
		fmt.Println("  (e.g. api.example.com, *.example.com). Leave out sign-in pages: their passwords would be readable.")
		list = settings.CleanHosts([]string{prompt("  Hosts, comma-separated (Enter for none)", strings.Join(cur.Watch, ", "))})
	}
	var v settingsView
	if err := putSettings(map[string]any{"watch": list, "watch_charles": false}, &v); err != nil {
		return err
	}
	fmt.Printf("  watching: %s (change with `mock watch add|rm` or in the dashboard)\n", orText(strings.Join(v.Watch, ", "), "only hosts with a mock"))
	return nil
}

// proxyOn sends macOS's HTTPS traffic to mock, and plain HTTP as web says.
func proxyOn(web plumbing.WebChoice) error {
	host, port := mockProxy()
	if err := readyForTraffic(host, port); err != nil {
		return err
	}
	changed, err := pointMacOSAtMock(host, port, web)
	for _, c := range changed {
		fmt.Println("  " + c)
	}
	if err != nil {
		return err
	}
	if len(changed) == 0 {
		fmt.Printf("  nothing to change: macOS already sends HTTPS to mock (%s:%d)\n", host, port)
	} else {
		fmt.Println("  previous settings saved: `mock setup proxy --off` puts them back")
	}
	fmt.Println("  " + plainHTTPNote(host, port))
	return nil
}

// pointMacOSAtMock points macOS's HTTPS proxy (and plain HTTP, per web) at
// mock, saving the settings from before; the caller has checked it is safe.
func pointMacOSAtMock(host string, port int, web plumbing.WebChoice) ([]string, error) {
	return plumbing.PointMacOSAt(host, port, web, statePath("proxy-backup.json"))
}

// readyForTraffic refuses to point macOS at mock while that would break
// browsing: mock must answer on its proxy port, and its certificate must be
// trusted (or every watched HTTPS site fails).
func readyForTraffic(host string, port int) error {
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	if _, running := serveStatus(); !running || !portTaken(addr) {
		return fmt.Errorf("mock serve isn't answering on %s, so macOS would send your traffic nowhere.\n"+
			"Start it first: `mock restart` (or `mock setup agent`), then check with `mock status`", addr)
	}
	return caReadyForTraffic()
}

// caReadyForTraffic refuses while mock's certificate isn't trusted: every
// watched HTTPS site would fail.
func caReadyForTraffic() error {
	ca, err := loadCACert(statePath("ca.pem"))
	if err != nil {
		return err
	}
	if !plumbing.CATrusted(ca.Leaf) {
		return fmt.Errorf("mock's certificate %q isn't trusted, so every watched HTTPS site would fail.\n"+
			"Trust it first: `mock setup trust`", ca.Leaf.Subject.CommonName)
	}
	return nil
}

// proxyOff stops macOS sending traffic to mock: the settings from before mock
// come back, except dead local proxies (like Charles's after it quit), which
// go direct, so browsing works afterwards.
func proxyOff() error {
	host, port := mockProxy()
	changed, err := macOSProxyOff(host, port)
	for _, c := range changed {
		fmt.Println("  " + c)
	}
	if err == nil && len(changed) == 0 {
		fmt.Println("  nothing to change: no network service sends traffic to mock or to a dead local proxy")
	}
	return err
}

func macOSProxyOff(host string, port int) ([]string, error) {
	return plumbing.MacOSProxyOff(statePath("proxy-backup.json"), plumbing.ProxySetting{Enabled: true, Server: host, Port: port})
}

// stopTrafficFirst refuses actions that would break HTTPS while macOS sends traffic to mock.
func stopTrafficFirst(what string) error {
	host, port := mockProxy()
	if !trafficGoesTo(host, port) {
		return nil
	}
	return fmt.Errorf("macOS or Charles sends traffic to mock, and %s would make every watched HTTPS site fail meanwhile.\n"+
		"Turn the proxy off first (`mock setup proxy --off`), and back on afterwards (`mock setup proxy --on`)", what)
}

// plainHTTPNote says where plain HTTP goes and how to change it.
func plainHTTPNote(host string, port int) string {
	if plumbing.SystemHTTPProxy() == net.JoinHostPort(host, strconv.Itoa(port)) {
		return "plain HTTP also goes to mock (`mock setup proxy --http off` sends it direct, which is safer)"
	}
	return "plain HTTP goes direct, so only HTTPS can be mocked (`mock setup proxy --http on` adds plain HTTP)"
}

func ensureCharlesChain(yes bool) error {
	cs, err := plumbing.ReadCharles(plumbing.CharlesConfigPath())
	if err != nil {
		return fmt.Errorf("Charles does not seem to be installed (%v); use `mock mode standalone`", err)
	}
	host, port := mockProxy()
	if cs.PointsAt(host, port) {
		fmt.Println("  Charles already forwards to mock")
		return nil
	}
	return editCharles("apply", "", host, port, yes)
}

func proxyToCharles() error {
	cs, err := plumbing.ReadCharles(plumbing.CharlesConfigPath())
	if err != nil {
		return err
	}
	port := cs.ProxyPort
	if port == 0 {
		port = 8888
	}
	changed, err := plumbing.PointMacOSAt("127.0.0.1", port, plumbing.WebOn, "") // Charles takes both, as before mock
	for _, c := range changed {
		fmt.Println("  " + c)
	}
	if err != nil {
		return err
	}
	if len(changed) == 0 {
		fmt.Printf("  macOS already sends traffic to Charles (127.0.0.1:%d)\n", port)
	}
	os.Remove(statePath("proxy-backup.json")) // a standalone-mode backup no longer applies
	if !plumbing.CharlesRunning() {
		fmt.Println("  starting Charles (macOS now sends traffic to it)…")
		return plumbing.LaunchCharles()
	}
	return nil
}

func modeCmd() *cobra.Command {
	var yes bool
	c := &cobra.Command{
		Use:   "mode [charles|standalone]",
		Short: "Show how traffic reaches mock, or switch between Charles and standalone mode",
		Long: "Without an argument, shows the current mode and checks that it works.\n\n" +
			"  mock mode charles      Charles stays your proxy and viewer and forwards to mock\n" +
			"  mock mode standalone   macOS sends traffic straight to mock; Charles is not needed",
		Args: cobra.MaximumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			if len(args) == 1 {
				return runMode(strings.ToLower(args[0]), yes, true)
			}
			return showMode()
		},
	}
	c.Flags().BoolVarP(&yes, "yes", "y", false, "accept defaults and do not ask before quitting Charles")
	return c
}

func showMode() error {
	cfg, err := settings.Open(statePath("config.json"))
	if err != nil {
		return err
	}
	mode := cfg.Get().Mode
	st, running := serveStatus()
	fmt.Printf("mode: %s\n", orText(mode, "not chosen yet (run `mock setup`)"))
	bad := 0
	check := func(ok bool, good, fix string) {
		if ok {
			fmt.Println("  ✓ " + good)
		} else {
			bad++
			fmt.Println("  ✗ " + fix)
		}
	}
	check(running, "mock serve is running", "mock serve is not running: `mock setup agent`")
	if running {
		check(st.PortsHeldBy == "launchd", "launchd holds mock's ports, so a crash can't free them for another program",
			"mock holds its own ports: if it crashes, any program could take them and get your traffic. `mock setup agent` lets launchd hold them")
	} else {
		for _, w := range portWarnings() {
			check(false, "", w)
		}
	}
	if ca, err := loadCACert(statePath("ca.pem")); err == nil {
		left := time.Until(ca.Leaf.NotAfter)
		check(left > 30*24*time.Hour, fmt.Sprintf("signing CA valid until %s", ca.Leaf.NotAfter.Format("2006-01-02")),
			fmt.Sprintf("signing CA expires %s: renew with `mock setup ca --new`, then `mock restart` and `mock setup trust`", ca.Leaf.NotAfter.Format("2006-01-02")))
		if inKeychain, err := plumbing.CAKeyInKeychain(statePath("ca.pem")); err == nil && mainRoot() && ca.Leaf.Subject.CommonName == "mockctl local CA" {
			check(inKeychain, "the CA's key is in the Keychain: other programs can't use it without your password",
				"the CA's key is in a file any program running as you can read: `mock setup ca --new` moves it into the Keychain")
		}
	}
	sys := plumbing.SystemHTTPSProxy()
	host, port := mockProxy()
	switch mode {
	case settings.ModeStandalone:
		check(sys == fmt.Sprintf("%s:%d", host, port), "macOS sends HTTPS to mock",
			fmt.Sprintf("macOS sends HTTPS to %s, not mock: `mock setup proxy --on`", orText(sys, "no proxy")))
		check(true, plainHTTPNote(host, port), "")
		if ca, err := loadCACert(statePath("ca.pem")); err == nil {
			check(plumbing.CATrusted(ca.Leaf), "mock's certificate is trusted", "mock's certificate is not trusted: `mock setup trust`")
		}
		if running {
			check(true, "decrypting hosts with a mock, plus watched hosts: "+orText(strings.Join(st.Watching, ", "), "none"), "")
		}
	case settings.ModeCharles:
		cs, err := plumbing.ReadCharles(plumbing.CharlesConfigPath())
		check(err == nil && plumbing.CharlesRunning(), "Charles is running", "Charles is not running, but macOS sends traffic to it: open Charles")
		if err == nil {
			check(cs.PointsAt(host, port), "Charles forwards to mock", "Charles does not forward to mock: `mock setup charles --apply`")
			want := fmt.Sprintf("127.0.0.1:%d", cs.ProxyPort)
			check(sys == want, "macOS sends traffic to Charles ("+want+")",
				fmt.Sprintf("macOS sends traffic to %s, not Charles: `mock mode charles`", orText(sys, "no proxy")))
		}
	}
	if bad > 0 {
		return exitError{code: 1}
	}
	return nil
}

func orText(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

func setupTrustCmd() *cobra.Command {
	var remove bool
	c := &cobra.Command{
		Use:   "trust [--remove]",
		Short: "Trust mock's certificate in your login keychain (needed in standalone mode)",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			if !remove {
				return ensureTrusted()
			}
			if err := stopTrafficFirst("removing the trust"); err != nil {
				return err
			}
			ca, err := loadCACert(statePath("ca.pem"))
			if err != nil {
				return err
			}
			certPath := statePath("ca-cert.pem")
			if err := plumbing.WriteCACert(ca.Leaf, certPath); err != nil {
				return err
			}
			if err := plumbing.UntrustCA(ca.Leaf, certPath); err != nil {
				return err
			}
			fmt.Printf("removed %q from your login keychain\n", ca.Leaf.Subject.CommonName)
			return nil
		},
	}
	c.Flags().BoolVar(&remove, "remove", false, "remove the certificate and its trust again")
	return c
}

func setupProxyCmd() *cobra.Command {
	var on, off, dryRun bool
	var plainHTTP string
	c := &cobra.Command{
		Use:   "proxy [--on [--dry-run] | --off | --http on|off]",
		Short: "Point macOS's HTTPS proxy at mock (--on), or put the previous setting back (--off)",
		Long: "--on sends the HTTPS traffic of every enabled network service to mock and saves the\n" +
			"previous settings in state/proxy-backup.json; --off puts them back.\n" +
			"Plain HTTP goes direct unless you add it with --http on (and stop with --http off): whatever\n" +
			"holds mock's port can read and change plain HTTP, so keeping it direct is safer.\n" +
			"macOS may require your password for this (asked in the terminal through sudo).",
		Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			web := plumbing.WebDefault
			switch strings.ToLower(plainHTTP) {
			case "":
			case "on":
				web = plumbing.WebOn
			case "off":
				web = plumbing.WebOff
			default:
				return fmt.Errorf("--http takes on or off, not %q", plainHTTP)
			}
			host, port := mockProxy()
			if plainHTTP != "" && !on {
				// Plain HTTP is added to, or taken from, an existing standalone setup.
				if sys := plumbing.SystemHTTPSProxy(); sys != net.JoinHostPort(host, strconv.Itoa(port)) {
					return fmt.Errorf("macOS sends HTTPS to %s, not mock, so --http has nothing to add to: it is for standalone mode (`mock mode standalone`)", orText(sys, "no proxy"))
				}
				on = true
			}
			switch {
			case on && dryRun:
				plan, err := plumbing.PlanMacOSProxy(host, port, web, statePath("proxy-backup.json"))
				if err != nil {
					return err
				}
				if len(plan) == 0 {
					fmt.Printf("nothing to change: macOS already sends HTTPS to %s:%d\n", host, port)
				}
				for _, p := range plan {
					fmt.Println("would set", p)
				}
				return nil
			case on:
				return proxyOn(web)
			case off:
				return proxyOff()
			}
			fmt.Printf("macOS sends HTTPS to %s, plain HTTP to %s\n", orText(plumbing.SystemHTTPSProxy(), "no proxy (direct)"), orText(plumbing.SystemHTTPProxy(), "no proxy (direct)"))
			services, err := plumbing.NetworkServices()
			if err != nil {
				return err
			}
			for _, svc := range services {
				if sp, err := plumbing.GetServiceProxy(svc); err == nil {
					fmt.Printf("  %-24s HTTPS %s, plain HTTP %s\n", svc, sp.Secure, sp.Web)
				}
			}
			if _, err := os.Stat(statePath("proxy-backup.json")); err == nil {
				fmt.Println("saved settings exist: `mock setup proxy --off` puts them back")
			}
			return nil
		},
	}
	c.Flags().BoolVar(&on, "on", false, "send macOS traffic to mock")
	c.Flags().BoolVar(&off, "off", false, "put the saved previous settings back")
	c.Flags().StringVar(&plainHTTP, "http", "", "on: send plain HTTP to mock too (to mock http:// sites); off: send it direct again")
	c.Flags().BoolVar(&dryRun, "dry-run", false, "with --on: only show what would change")
	c.MarkFlagsMutuallyExclusive("on", "off")
	c.MarkFlagsMutuallyExclusive("off", "http")
	return c
}

func watchCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "watch",
		Short: "Hosts always shown in Traffic (list; add, rm, charles on|off, credentials on|off)",
		Long: "Watched hosts are decrypted and logged even when no mock targets them, so their\n" +
			"requests show in the dashboard's Traffic panel and can be mocked from there.\n" +
			"Everything else passes through untouched.",
		Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			v, err := getSettings()
			if err != nil {
				return err
			}
			if flagJSON {
				return printJSON(v)
			}
			fmt.Printf("watched hosts:  %s\n", orText(strings.Join(v.Watch, ", "), "(none)"))
			state := "off"
			if v.WatchCharles {
				state = "on"
			}
			fmt.Printf("Charles's SSL Proxying hosts (%s): %s\n", state, orText(strings.Join(v.CharlesHosts, ", "), "(none found)"))
			if st, ok := serveStatus(); ok {
				fmt.Printf("in effect:      %s\n", orText(strings.Join(st.Watching, ", "), "(none)"))
			}
			if v.KeepCredentials {
				fmt.Println("credentials:    kept in the traffic log (`mock watch credentials off` hides them)")
			} else {
				fmt.Println("credentials:    hidden in the traffic log (cookies, authorization, token headers)")
			}
			return nil
		},
	}
	edit := func(use, short string, fn func(cur []string, args []string) []string) *cobra.Command {
		return &cobra.Command{
			Use: use, Short: short, Args: cobra.MinimumNArgs(1),
			RunE: func(_ *cobra.Command, args []string) error {
				v, err := getSettings()
				if err != nil {
					return err
				}
				if err := putSettings(map[string]any{"watch": fn(v.Watch, settings.CleanHosts(args))}, &v); err != nil {
					return err
				}
				fmt.Printf("watched hosts: %s\n", orText(strings.Join(v.Watch, ", "), "(none)"))
				return nil
			},
		}
	}
	c.AddCommand(
		edit("add <host-pattern>...", "Watch more hosts, e.g. api.example.com or '*.example.com'", func(cur, args []string) []string { return append(cur, args...) }),
		edit("rm <host-pattern>...", "Stop watching hosts", func(cur, args []string) []string {
			return slices.DeleteFunc(cur, func(h string) bool { return slices.Contains(args, h) })
		}),
		&cobra.Command{
			Use: "charles on|off", Short: "Also watch the hosts in Charles's SSL Proxying list", Args: cobra.ExactArgs(1),
			RunE: func(_ *cobra.Command, args []string) error {
				if args[0] != "on" && args[0] != "off" {
					return errors.New("use `mock watch charles on` or `mock watch charles off`")
				}
				return putSettings(map[string]any{"watch_charles": args[0] == "on"}, nil)
			},
		},
		&cobra.Command{
			Use:   "credentials on|off",
			Short: "Keep cookie and authorization values in the traffic log (off: hidden as captured)",
			Long: "By default, cookie and authorization values and headers named like a token or secret\n" +
				"are hidden as traffic is captured, so nothing that reads the log can take them. `on`\n" +
				"keeps them for traffic captured from then on; what was hidden stays hidden.",
			Args: cobra.ExactArgs(1),
			RunE: func(_ *cobra.Command, args []string) error {
				if args[0] != "on" && args[0] != "off" {
					return errors.New("use `mock watch credentials on` or `mock watch credentials off`")
				}
				if err := putSettings(map[string]any{"keep_credentials": args[0] == "on"}, nil); err != nil {
					return err
				}
				if args[0] == "on" {
					fmt.Println("credentials are now kept in the traffic log, for new traffic")
				} else {
					fmt.Println("credentials are now hidden in the traffic log, for new traffic")
				}
				return nil
			},
		},
	)
	return c
}
