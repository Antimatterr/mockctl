package main

import (
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/Antimatterr/mockctl/internal/control"
	"github.com/Antimatterr/mockctl/internal/plumbing"
	"github.com/Antimatterr/mockctl/internal/settings"
)

func setupCmd() *cobra.Command {
	var mode string
	var yes bool
	c := &cobra.Command{
		Use:   "setup [--mode charles|standalone]",
		Short: "Guided setup: choose Charles or standalone mode, then run its steps",
		Long: "Asks how mock should receive traffic, then runs the steps for that mode:\n\n" +
			"  charles     Charles stays your proxy and viewer and forwards to mock\n" +
			"              (background service, Charles External Proxy, macOS proxy → Charles).\n" +
			"  standalone  macOS sends traffic straight to mock; Charles is not needed\n" +
			"              (background service, trust mock's certificate, watched hosts, macOS proxy → mock).\n\n" +
			"Each step is also a command of its own (`mock setup agent|trust|proxy|charles`, `mock watch`).\n" +
			"Switch modes later with `mock mode charles|standalone`.",
		Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			if mode == "" {
				mode = askMode()
			}
			return runMode(mode, yes, true)
		},
	}
	c.Flags().StringVar(&mode, "mode", "", "charles or standalone (asked if not given)")
	c.Flags().BoolVarP(&yes, "yes", "y", false, "accept defaults and do not ask before quitting Charles")
	c.AddCommand(setupAgentCmd(), setupTrustCmd(), setupProxyCmd(), setupCharlesCmd(), setupCACmd(), setupUninstallCmd())
	return c
}

func setupCACmd() *cobra.Command {
	var p12, password, certOut string
	var renew, yes bool
	c := &cobra.Command{
		Use:   "ca [--p12 charles.p12]",
		Short: "Show the signing CA, or import Charles's root CA so browsers already trust mock's certificates",
		Long: "Without flags, shows which CA mock signs certificates with.\n\n" +
			"To reuse Charles's root CA (already trusted by your Mac), export it from Charles:\n" +
			"  Help → SSL Proxying → Export Charles Root Certificate and Private Key… (.p12)\n" +
			"then run:  mock setup ca --p12 ~/Desktop/charles.p12   (and `mock restart`).",
		Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			caPath := filepath.Join(rootDir(), "state", "ca.pem")
			if renew {
				return renewCA(caPath, yes)
			}
			if p12 != "" {
				if password == "" {
					password = os.Getenv("MOCKCTL_P12_PASSWORD")
				}
				if password == "" {
					fmt.Print("p12 password: ")
					b, err := term.ReadPassword(int(os.Stdin.Fd()))
					fmt.Println()
					if err != nil {
						return err
					}
					password = string(b)
				}
				cert, err := plumbing.ImportP12(abs(p12), password, caPath)
				if err != nil {
					return err
				}
				fmt.Printf("imported CA %q into %s\nrun `mock restart` to start signing with it\n", cert.Subject.CommonName, caPath)
				return nil
			}
			ca, err := loadCACert(caPath)
			if err != nil {
				return fmt.Errorf("%v (it is created on the first `mock serve`)", err)
			}
			fmt.Printf("signing CA: %q (%s), valid until %s\n", ca.Leaf.Subject.CommonName, caPath, ca.Leaf.NotAfter.Format("2006-01-02"))
			if certOut != "" {
				pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.Leaf.Raw})
				if err := os.WriteFile(abs(certOut), pemBytes, 0o644); err != nil {
					return err
				}
				fmt.Printf("wrote the public certificate to %s\n", certOut)
			}
			if _, err := ca.Leaf.Verify(x509.VerifyOptions{}); err != nil {
				fmt.Println("this CA is NOT trusted by macOS. That's fine for hosts Charles decrypts first (chain Charles → mock).")
				fmt.Println("For other hosts, import Charles's CA (see --help) or trust this one in Keychain Access.")
			} else {
				fmt.Println("this CA is trusted by macOS")
			}
			return nil
		},
	}
	c.Flags().StringVar(&p12, "p12", "", "PKCS#12 file with a CA certificate and private key")
	c.Flags().StringVar(&password, "password", "", "p12 password (or env MOCKCTL_P12_PASSWORD; prompted if empty)")
	c.Flags().StringVar(&certOut, "cert-out", "", "also write the CA's public certificate (PEM) to this file")
	c.Flags().BoolVar(&renew, "new", false, "replace the signing CA with a new one, in one go: proxy off meanwhile, restart, trust the new CA (your password), proxy back on")
	c.Flags().BoolVarP(&yes, "yes", "y", false, "do not ask before replacing the CA")
	return c
}

// renewCA replaces mock's own signing CA: the old one is removed from the
// keychain, a new one is generated, and the user is told how to trust it.
// renewCA replaces mock's signing CA in one go. HTTPS through mock would
// fail between the old CA losing its trust and the new one getting it, so the
// macOS proxy goes off meanwhile; mock restarts with the new CA, macOS is
// asked to trust it, and the proxy comes back the way it was.
func renewCA(caPath string, yes bool) error {
	old, oldErr := loadCACert(caPath)
	if oldErr == nil && old.Leaf.Subject.CommonName != "mockctl local CA" {
		return fmt.Errorf("the current CA %q was imported; import a new one with --p12 instead", old.Leaf.Subject.CommonName)
	}
	if oldErr == nil && !yes && !confirm("Replace mock's signing CA? The macOS proxy goes off meanwhile; mock restarts, and macOS asks for your password to trust the new CA.") {
		return fmt.Errorf("cancelled")
	}
	host, port := mockProxy()
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	httpsOn, httpOn := plumbing.SystemHTTPSProxy() == addr, plumbing.SystemHTTPProxy() == addr
	step := 0
	say := func(title string) { step++; fmt.Printf("\n[%d] %s\n", step, title) }

	if httpsOn || httpOn {
		say("macOS proxy off while the CA changes")
		if err := proxyOff(); err != nil {
			return err
		}
	}
	say("new signing CA")
	if oldErr == nil {
		if plumbing.CATrusted(old.Leaf) {
			certPath := statePath("ca-cert.pem")
			if err := plumbing.WriteCACert(old.Leaf, certPath); err == nil {
				if err := plumbing.UntrustCA(old.Leaf, certPath); err != nil {
					return err
				}
				fmt.Println("  removed the old CA from your keychain")
			}
		}
		if err := os.Remove(caPath); err != nil {
			return err
		}
	}
	ca, _, err := plumbing.EnsureCA(caPath, mainRoot())
	if err != nil {
		return err
	}
	where := "its private key is in this folder"
	if mainRoot() {
		where = "its private key is in the Keychain: other programs can't use it without your password"
	}
	fmt.Printf("  valid until %s; %s\n", ca.Leaf.NotAfter.Format("2006-01-02"), where)
	finish := "`mock setup trust`"
	if httpsOn || httpOn {
		finish += " and `mock setup proxy --on`"
	}

	if plumbing.AgentLoaded() {
		say("restart mock with the new CA")
		if err := restartServe(); err != nil {
			return fmt.Errorf("%v\nThe new CA is in place: once mock runs, finish with %s", err, finish)
		}
	} else {
		fmt.Println("  the background service isn't installed: `mock setup agent` starts mock with the new CA")
	}
	if cfg, err := settings.Open(statePath("config.json")); err == nil && cfg.Get().Mode == settings.ModeCharles {
		fmt.Println("\nCharles mode: Charles doesn't need mock's CA trusted, so that step is skipped")
	} else {
		say("trust the new CA (macOS asks for your password)")
		if err := ensureTrusted(); err != nil {
			return fmt.Errorf("%v\nThe new CA is in place: finish with %s", err, finish)
		}
	}
	if httpsOn || httpOn {
		say("macOS proxy back on")
		web := plumbing.WebOff
		if httpOn {
			web = plumbing.WebOn
		}
		if err := proxyOn(web); err != nil {
			return err
		}
	}
	fmt.Println("\ndone: mock signs with the new CA")
	return nil
}

func setupAgentCmd() *cobra.Command {
	var uninstall bool
	var upstream string
	c := &cobra.Command{
		Use:   "agent",
		Short: "Install the LaunchAgent that keeps `mock serve` running (starts at login)",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			if uninstall {
				host, port := mockProxy() // ask while mock still answers
				if err := plumbing.UninstallAgent(); err != nil {
					return err
				}
				fmt.Println("LaunchAgent removed; mock serve is stopped")
				if trafficGoesTo(host, port) {
					fmt.Printf("warning: macOS or Charles still sends traffic to %s:%d, where nothing listens now,\n"+
						"so any program could take the port and receive it. Run `mock setup proxy --off` or `mock mode charles`,\n"+
						"or `mock setup uninstall` to undo everything.\n", host, port)
				}
				return nil
			}
			return installAgent(upstream)
		},
	}
	c.Flags().BoolVar(&uninstall, "uninstall", false, "stop and remove the LaunchAgent")
	c.Flags().StringVar(&upstream, "upstream", "", "run serve with --upstream (the mock → Charles chain)")
	return c
}

// installAgent installs (or reinstalls) the LaunchAgent and waits for serve.
func installAgent(upstream string) error {
	bin, err := os.Executable()
	if err != nil {
		return err
	}
	if bin, err = filepath.EvalSymlinks(bin); err != nil {
		return err
	}
	if strings.Contains(bin, "go-build") {
		return fmt.Errorf("run this from an installed binary (`make install`), not `go run`")
	}
	var extra []string
	if upstream != "" {
		extra = append(extra, "--upstream", upstream)
	}
	if err := checkKeyAccess(); err != nil {
		return err
	}
	b := beforeRestart() // ask while the old mock may still answer
	path, err := plumbing.InstallAgent(bin, rootDir(), extra, agentSockets())
	if err == nil {
		fmt.Printf("installed %s\n", path)
		err = waitForServe()
	}
	return afterRestart(b, err)
}

// agentSockets are the ports launchd holds for mock serve.
func agentSockets() []plumbing.AgentSocket {
	var list []plumbing.AgentSocket
	for _, s := range [][2]string{{"proxy", defaultProxyAddr}, {"control", defaultControlAddr}} {
		host, port, _ := net.SplitHostPort(s[1])
		list = append(list, plumbing.AgentSocket{Name: s[0], Host: host, Port: port})
	}
	return list
}

func waitForServe() error {
	c, err := api()
	for i := 0; i < 30; i++ {
		if err == nil {
			var st control.Status
			if c.Get("/api/status", &st) == nil {
				fmt.Printf("mock serve is up: proxy %s, dashboard http://%s\n", st.ProxyAddr, st.ControlAddr)
				return nil
			}
		}
		time.Sleep(300 * time.Millisecond)
		c, err = api()
	}
	return fmt.Errorf("mock serve did not come up; check %s", filepath.Join(rootDir(), "state", "logs", "serve.log"))
}

func setupCharlesCmd() *cobra.Command {
	var apply, disable, yes bool
	var restore, host string
	var port int
	c := &cobra.Command{
		Use:   "charles [--apply | --disable | --restore <backup>]",
		Short: "Point Charles's External Proxy at mock (Charles → mock chain)",
		Long: "Without flags, shows the current Charles External Proxy setting.\n\n" +
			"--apply quits Charles (its unsaved session is lost), backs up its config into\n" +
			"state/backups/, sets External Proxy (HTTP + HTTPS) to 127.0.0.1:8899, and relaunches\n" +
			"Charles. The same setting can be made by hand in Proxy → External Proxy Settings.",
		Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			switch {
			case restore != "":
				return editCharles("restore", abs(restore), host, port, yes)
			case apply:
				return editCharles("apply", "", host, port, yes)
			case disable:
				return editCharles("disable", "", host, port, yes)
			}
			st, err := plumbing.ReadCharles(plumbing.CharlesConfigPath())
			if err != nil {
				return err
			}
			fmt.Println("charles:", st.Describe(host, port))
			if !st.PointsAt(host, port) {
				fmt.Println("run `mock setup charles --apply`, or set it by hand in Proxy → External Proxy Settings")
			}
			return nil
		},
	}
	c.Flags().BoolVar(&apply, "apply", false, "set External Proxy to mock")
	c.Flags().BoolVar(&disable, "disable", false, "turn External Proxy off")
	c.Flags().StringVar(&restore, "restore", "", "put back a config backup from state/backups/")
	c.Flags().BoolVarP(&yes, "yes", "y", false, "do not ask before quitting Charles")
	c.Flags().StringVar(&host, "host", "127.0.0.1", "mock proxy host")
	c.Flags().IntVar(&port, "port", 8899, "mock proxy port")
	return c
}

// editCharles changes Charles's External Proxy ("apply" points it at
// host:port, "disable" turns it off) or puts back a config backup ("restore").
// Charles only reads its config at startup and rewrites it on quit, so a
// running Charles is quit first and relaunched afterwards.
func editCharles(action, restoreFrom, host string, port int, yes bool) error {
	cfg := plumbing.CharlesConfigPath()
	if _, err := plumbing.ReadCharles(cfg); err != nil {
		return fmt.Errorf("reading Charles's config (is Charles installed?): %v", err)
	}
	wasRunning := plumbing.CharlesRunning()
	if wasRunning {
		if !yes && !confirm("Charles will quit and relaunch; its current unsaved session will be lost. Continue?") {
			return fmt.Errorf("cancelled")
		}
		fmt.Println("quitting Charles…")
		if err := plumbing.QuitCharles(20 * time.Second); err != nil {
			return err
		}
	}
	backup, err := plumbing.BackupFile(cfg, filepath.Join(rootDir(), "state", "backups"))
	if err != nil {
		return err
	}
	fmt.Println("backed up Charles config to", backup)
	if action == "restore" {
		data, err := os.ReadFile(restoreFrom)
		if err != nil {
			return err
		}
		if err := os.WriteFile(cfg, data, 0o644); err != nil {
			return err
		}
		fmt.Println("restored", restoreFrom)
	} else {
		enable := action == "apply"
		if err := plumbing.SetCharlesExternalProxy(cfg, host, port, enable); err != nil {
			return err
		}
		after, err := plumbing.ReadCharles(cfg)
		if err != nil || (enable && !after.PointsAt(host, port)) {
			os.WriteFile(cfg, mustRead(backup), 0o644)
			return fmt.Errorf("the edited config did not read back correctly; restored the backup (%v)", err)
		}
		fmt.Println("charles:", after.Describe(host, port))
	}
	if wasRunning {
		fmt.Println("relaunching Charles…")
		if err := plumbing.LaunchCharles(); err != nil {
			return fmt.Errorf("the config change is saved, but Charles did not relaunch; open it yourself (%v)", err)
		}
	}
	return nil
}

func mustRead(path string) []byte {
	b, _ := os.ReadFile(path)
	return b
}

func confirm(q string) bool {
	fmt.Print(q + " [y/N] ")
	line, _ := stdin.ReadString('\n')
	return strings.EqualFold(strings.TrimSpace(line), "y")
}

func restartCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "restart",
		Short: "Restart `mock serve` through the LaunchAgent (after `make install`)",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			return restartServe()
		},
	}
}

// devServer is where `npm run dev` (in web/) serves the dashboard with hot reload.
const devServer = "http://127.0.0.1:5173"

func openCmd() *cobra.Command {
	var dev bool
	c := &cobra.Command{
		Use:   "open [--dev]",
		Short: "Open the dashboard in the browser (signs you in with a one-time link)",
		Long: "Opens the dashboard and signs you in with a one-time link.\n" +
			"--dev opens the dashboard's development server instead (`npm run dev` in web/),\n" +
			"which forwards API calls to this mock serve.",
		Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error { return openDashboard(dev) },
	}
	c.Flags().BoolVar(&dev, "dev", false, "open the development server ("+devServer+") instead")
	return c
}

func setupUninstallCmd() *cobra.Command {
	var yes, purge bool
	c := &cobra.Command{
		Use:   "uninstall [--purge]",
		Short: "Undo everything setup changed: macOS proxy, Charles External Proxy, certificate trust, background service",
		Long: "Puts back the macOS proxy saved by `mock setup proxy --on`, turns off Charles's External\n" +
			"Proxy if it points at mock (this quits and relaunches Charles), removes mock's own CA from\n" +
			"your keychain, and removes the background service. --purge also deletes your mocks and\n" +
			"settings (~/.mockctl). Remove the program itself afterwards: the command to do so is printed at the end.",
		Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			var problems []string
			note := func(err error) {
				if err != nil {
					problems = append(problems, err.Error())
				}
			}
			fmt.Println("[1/4] macOS proxy")
			note(proxyOff())

			fmt.Println("[2/4] Charles External Proxy")
			host, port := mockProxy()
			if cs, err := plumbing.ReadCharles(plumbing.CharlesConfigPath()); err == nil && cs.PointsAt(host, port) {
				note(editCharles("disable", "", host, port, yes))
			} else {
				fmt.Println("  nothing to undo")
			}

			fmt.Println("[3/4] Certificate trust")
			if ca, err := loadCACert(statePath("ca.pem")); err == nil && ca.Leaf.Subject.CommonName == "mockctl local CA" && plumbing.CATrusted(ca.Leaf) {
				certPath := statePath("ca-cert.pem")
				if err := plumbing.WriteCACert(ca.Leaf, certPath); err != nil {
					note(err)
				} else {
					note(plumbing.UntrustCA(ca.Leaf, certPath))
					fmt.Println("  removed \"mockctl local CA\" from your keychain")
				}
			} else {
				fmt.Println("  nothing to undo (Charles's CA, if imported, is left alone)")
			}

			fmt.Println("[4/4] Background service")
			note(plumbing.UninstallAgent())
			fmt.Println("  removed")

			if purge {
				dir := rootDir()
				if yes || confirm(fmt.Sprintf("Delete %s (your mocks, settings and logs)?", dir)) {
					note(os.RemoveAll(dir))
					if mainRoot() {
						note(plumbing.DeleteKeychainKey(plumbing.CAKeyTag))
					}
					fmt.Println("deleted", dir)
				}
			}
			if len(problems) > 0 {
				return fmt.Errorf("finished with problems:\n  %s", strings.Join(problems, "\n  "))
			}
			fmt.Println("\nmockctl's changes are undone. " + removeProgramHint())
			return nil
		},
	}
	c.Flags().BoolVar(&purge, "purge", false, "also delete your mocks and settings")
	c.Flags().BoolVarP(&yes, "yes", "y", false, "do not ask before quitting Charles or deleting data")
	return c
}

// removeProgramHint says how to delete the mock program itself: with Homebrew
// if it came from there, else by deleting the file (and its gomock link).
func removeProgramHint() string {
	bin, err := os.Executable()
	if err != nil {
		return "Delete the mock program (and gomock) to finish."
	}
	if real, err := filepath.EvalSymlinks(bin); err == nil && strings.Contains(real, "/Cellar/") {
		return "Remove the program with `brew uninstall mockctl`."
	}
	return fmt.Sprintf("Remove the program with: rm -f %s %s", bin, filepath.Join(filepath.Dir(bin), "gomock"))
}
