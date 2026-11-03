package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/Antimatterr/mockctl/internal/control"
	"github.com/Antimatterr/mockctl/internal/engine"
	"github.com/Antimatterr/mockctl/internal/events"
	"github.com/Antimatterr/mockctl/internal/flowlog"
	"github.com/Antimatterr/mockctl/internal/hold"
	"github.com/Antimatterr/mockctl/internal/plumbing"
	"github.com/Antimatterr/mockctl/internal/rules"
	"github.com/Antimatterr/mockctl/internal/settings"
	"github.com/Antimatterr/mockctl/internal/uimocks"
	"github.com/Antimatterr/mockctl/web"
)

func serveCmd() *cobra.Command {
	var o serveOptions
	c := &cobra.Command{
		Use:   "serve",
		Short: "Run the proxy and the control API (the LaunchAgent runs this)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			return serve(ctx, o)
		},
	}
	f := c.Flags()
	f.StringVar(&o.proxyAddr, "proxy", defaultProxyAddr, "proxy listen address (under the LaunchAgent, launchd's ports win)")
	f.StringVar(&o.controlAddr, "control", defaultControlAddr, "control API and dashboard listen address (likewise)")
	f.StringVar(&o.upstream, "upstream", "", "send all outgoing traffic through this proxy, e.g. http://127.0.0.1:8888 (mock → Charles chain)")
	f.BoolVar(&o.upstreamInsecure, "upstream-insecure", false, "do not verify TLS certificates of real servers")
	f.DurationVar(&o.pauseTimeout, "pause-timeout", 5*time.Minute, "auto-release held flows after this long (rules can override with pause_timeout)")
	f.StringSliceVar(&o.watch, "watch", nil, "extra host patterns to always show in Traffic, on top of `mock watch`")
	f.BoolVarP(&o.verbose, "verbose", "v", false, "also log every proxied connection (names every host this Mac connects to)")
	f.BoolVar(&o.allowRemote, "allow-remote", false, "allow listening on non-loopback addresses (exposes the proxy to the network)")
	return c
}

type serveOptions struct {
	proxyAddr, controlAddr, upstream string
	upstreamInsecure                 bool
	pauseTimeout                     time.Duration
	watch                            []string
	verbose                          bool
	allowRemote                      bool
}

// serve runs until ctx ends. The API token exists only while it runs: a new one
// is written once both ports are ours, and it is deleted before they are let go.
func serve(ctx context.Context, o serveOptions) error {
	if _, err := listenPorts(o.allowRemote, o.proxyAddr, o.controlAddr); err != nil {
		return err
	}
	root := rootDir()
	state := filepath.Join(root, "state")
	logger := log.New(os.Stderr, "", log.LstdFlags)
	// Everything under state/ is private: the CA key, the API token, pasted
	// mocks and traffic details.
	syscall.Umask(0o077)
	if err := os.MkdirAll(state, 0o700); err != nil {
		return err
	}
	privatize(root, state)
	logFile := filepath.Join(state, "logs", "serve.log")
	trimLog(logFile, logger)
	proxyLn, controlLn, heldBy, err := listen(o.proxyAddr, o.controlAddr)
	if err != nil {
		return err
	}
	defer proxyLn.Close() // by then usually closed by Shutdown already
	defer controlLn.Close()
	// Ports from launchd come from the agent's plist, which may differ from the flags.
	proxyAddr, controlAddr, upstream := proxyLn.Addr().String(), controlLn.Addr().String(), o.upstream
	blocked, err := listenPorts(o.allowRemote, proxyAddr, controlAddr)
	if err != nil {
		return err
	}
	token, err := newToken()
	if err != nil {
		return err
	}
	ca, generated, err := plumbing.EnsureCA(filepath.Join(state, "ca.pem"), mainRoot())
	if err != nil {
		return err
	}
	if generated {
		logger.Printf("created a new signing CA in %s (run `mock setup ca` to use Charles's CA instead)", filepath.Join(state, "ca.pem"))
	}

	cfg, err := settings.Open(filepath.Join(state, "config.json"))
	if err != nil {
		return err
	}
	bus := events.NewBus()
	rs := rules.NewHolder()
	mocks, err := uimocks.Open(filepath.Join(state, "mocks.json"), rs, bus)
	if err != nil {
		return err
	}
	holds := hold.New(bus)
	flows := flowlog.New(bus)
	eng, err := engine.New(engine.Config{
		CA: ca, Upstream: upstream, UpstreamInsecure: o.upstreamInsecure, PauseTimeout: o.pauseTimeout, Logf: logger.Printf, Verbose: o.verbose,
		BlockedPorts: blocked, OnRefused: func() { bus.Publish("status", struct{}{}) },
	}, rs, holds, flows)
	if err != nil {
		return err
	}
	watcher := &hostWatcher{eng: eng, bus: bus, cfg: cfg, extra: o.watch, logf: logger.Printf}
	ctl := &control.Server{
		Holds: holds, Flows: flows, Engine: eng, Mocks: mocks, Bus: bus, Web: web.Dist(),
		Settings: cfg, ApplyWatch: watcher.apply, CharlesHosts: watcher.charlesHosts,
		Token: token, Version: version, ProxyAddr: proxyAddr, ControlAddr: controlAddr,
		MacOSProxy: func() control.MacOSProxy { return macOSProxyState(proxyAddr) },
		SetMacOSProxy: func(on bool) ([]string, error) {
			host, p, _ := net.SplitHostPort(proxyAddr)
			port, _ := strconv.Atoi(p)
			if !on {
				return macOSProxyOff(host, port)
			}
			if err := caReadyForTraffic(); err != nil { // mock answers: this is it
				return nil, err
			}
			return pointMacOSAtMock(host, port, plumbing.WebDefault)
		},
		Upstream: upstream, CA: ca.Leaf.Subject.CommonName, Started: time.Now(), PortsHeldBy: heldBy, Logf: logger.Printf,
	}

	// Only now, holding both ports, publish the new token: a second `mock serve`
	// started by accident fails in listen and never replaces a running one's token.
	tokenPath := filepath.Join(state, "token")
	if err := plumbing.WritePrivate(tokenPath, []byte(token+"\n")); err != nil {
		return err
	}
	// No write timeouts: held flows, long-polls and the event stream stay open.
	proxySrv := &http.Server{Handler: eng.Handler(), ReadHeaderTimeout: time.Minute, ErrorLog: logger}
	controlSrv := &http.Server{Handler: ctl.Handler(), ReadHeaderTimeout: 10 * time.Second, ErrorLog: logger}

	go watcher.run(ctx)
	go func() {
		t := time.NewTicker(time.Hour)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				trimLog(logFile, logger)
			}
		}
	}()
	errc := make(chan error, 2)
	go func() { errc <- proxySrv.Serve(proxyLn) }()
	go func() { errc <- controlSrv.Serve(controlLn) }()

	logger.Printf("mockctl %s: proxy %s, dashboard http://%s, root %s (ports held by %s)", version, proxyAddr, controlAddr, root, heldBy)
	logger.Printf("signing CA: %s; upstream: %s", ca.Leaf.Subject.CommonName, orDirect(upstream))
	if total, on := mocks.Counts(); total > 0 {
		logger.Printf("mocks: %d on (of %d)", on, total)
	}

	var serveErr error
	select {
	case <-ctx.Done():
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			serveErr = err
		}
	}
	// Delete the token while the ports are still ours, so it can only be ours:
	// no newer `mock serve` can have started and written its own yet.
	removeToken(tokenPath, token)
	logger.Printf("shutting down")
	holds.ResumeAll()
	shut, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	controlSrv.Shutdown(shut)
	proxySrv.Shutdown(shut)
	return serveErr
}

// macOSProxyState is where macOS sends traffic now, and whether that is mock.
func macOSProxyState(proxyAddr string) control.MacOSProxy {
	https, http := plumbing.SystemProxies()
	return control.MacOSProxy{HTTPS: orDirect(https), HTTP: orDirect(http), ToMock: https == proxyAddr, HTTPToMock: http == proxyAddr}
}

// hostWatcher keeps the engine's watched hosts in sync with the settings
// (`mock watch`), --watch, and Charles's SSL Proxying list. Charles rewrites
// its config when it quits, so that file is polled for changes.
type hostWatcher struct {
	eng   *engine.Engine
	bus   *events.Bus
	cfg   *settings.Store
	extra []string
	logf  func(string, ...any)

	mu      sync.Mutex
	lastMod time.Time
	charles []string
}

func (w *hostWatcher) run(ctx context.Context) {
	w.refreshCharles()
	w.apply()
	t := time.NewTicker(10 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if w.refreshCharles() {
				w.apply()
			}
		}
	}
}

// refreshCharles re-reads Charles's SSL hosts if its config changed.
func (w *hostWatcher) refreshCharles() bool {
	path := plumbing.CharlesConfigPath()
	fi, err := os.Stat(path)
	w.mu.Lock()
	defer w.mu.Unlock()
	if err != nil || fi.ModTime().Equal(w.lastMod) {
		return false
	}
	w.lastMod = fi.ModTime()
	st, err := plumbing.ReadCharles(path)
	if err != nil {
		w.logf("watch: reading Charles SSL hosts: %v", err)
		return false
	}
	w.charles = st.SSLHosts
	return true
}

func (w *hostWatcher) charlesHosts() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.charles)
}

func (w *hostWatcher) apply() {
	c := w.cfg.Get()
	hosts := append(slices.Clone(w.extra), c.Watch...)
	if c.WatchCharles {
		hosts = append(hosts, w.charlesHosts()...)
	}
	w.eng.SetKeepCredentials(c.KeepCredentials)
	if err := w.eng.SetWatch(dedupe(hosts)); err != nil {
		w.logf("watch: %v", err)
		return
	}
	w.logf("watching: %s", orNone(strings.Join(w.eng.Watching(), ", ")))
	w.bus.Publish("status", struct{}{})
}

func dedupe(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, h := range in {
		h = strings.ToLower(strings.TrimSpace(h))
		if h != "" && !seen[h] {
			seen[h] = true
			out = append(out, h)
		}
	}
	return out
}

// listenPorts checks that mock only listens on this Mac (an open proxy on the
// network would relay anyone's traffic) and returns its ports.
func listenPorts(allowRemote bool, addrs ...string) ([]int, error) {
	var ports []int
	for _, a := range addrs {
		host, port, err := net.SplitHostPort(a)
		if err != nil {
			return nil, fmt.Errorf("%q: %v", a, err)
		}
		ip := net.ParseIP(host)
		if !allowRemote && host != "localhost" && (ip == nil || !ip.IsLoopback()) {
			return nil, fmt.Errorf("%s is not a loopback address; mock would be reachable from the network (use 127.0.0.1, or --allow-remote)", a)
		}
		p, _ := strconv.Atoi(port)
		ports = append(ports, p)
	}
	return ports, nil
}

// privatize makes the data folders 0700 and the files in them 0600, fixing
// installs made before the permissions were tightened.
func privatize(root, state string) {
	for _, dir := range []string{root, state} {
		os.Chmod(dir, 0o700)
	}
	filepath.WalkDir(state, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			os.Chmod(path, 0o700)
		} else {
			os.Chmod(path, 0o600)
		}
		return nil
	})
}

const maxLogSize = 10 << 20

// trimLog empties the log once it passes 10 MB. launchd keeps the file open
// in append mode, so truncating it in place is safe.
func trimLog(path string, logger *log.Logger) {
	if fi, err := os.Stat(path); err == nil && fi.Size() > maxLogSize {
		if os.Truncate(path, 0) == nil {
			logger.Printf("log passed %d MB and was emptied", maxLogSize>>20)
		}
	}
}

func orDirect(s string) string {
	if s == "" {
		return "direct"
	}
	return s
}

// listen takes the proxy and dashboard ports. Under the LaunchAgent, launchd
// holds both for as long as the agent is loaded and hands them over at every
// start, so a crash never frees them (see plumbing.AgentSocket). Started by
// hand, or by an agent installed before that, mock listens itself.
func listen(proxyAddr, controlAddr string) (proxy, control net.Listener, heldBy string, err error) {
	proxy, perr := plumbing.LaunchdListener("proxy")
	control, cerr := plumbing.LaunchdListener("control")
	if perr == nil && cerr == nil {
		return proxy, control, "launchd", nil
	}
	for _, l := range []net.Listener{proxy, control} {
		if l != nil {
			l.Close()
		}
	}
	if !errors.Is(perr, plumbing.ErrNotLaunchd) || !errors.Is(cerr, plumbing.ErrNotLaunchd) {
		return nil, nil, "", fmt.Errorf("taking the ports from launchd: %v", errors.Join(perr, cerr))
	}
	if proxy, err = listenTCP(proxyAddr, "proxy"); err != nil {
		return nil, nil, "", err
	}
	if control, err = listenTCP(controlAddr, "dashboard"); err != nil {
		proxy.Close()
		return nil, nil, "", err
	}
	return proxy, control, "mock", nil
}

// listenTCP listens on addr; if another program has the port, it says which.
func listenTCP(addr, what string) (net.Listener, error) {
	l, err := net.Listen("tcp", addr)
	if !errors.Is(err, syscall.EADDRINUSE) {
		if err != nil {
			return nil, fmt.Errorf("%s port %s: %v", what, addr, err)
		}
		return l, nil
	}
	_, p, _ := net.SplitHostPort(addr)
	port, _ := strconv.Atoi(p)
	msg := fmt.Sprintf("%s port %s is taken by %s", what, addr, orText(plumbing.PortHolder(port),
		"a program you can't see (another user's or the system's; `sudo lsof -nP -iTCP:"+p+" -sTCP:LISTEN` names it)"))
	if what == "proxy" {
		msg += ".\nIf macOS or Charles sends traffic to this port, that program receives it now"
	}
	return nil, errors.New(msg + " (another `mock serve`? check `mock status`)")
}

// newToken returns a new API token: 192 random bits, hex-encoded.
func newToken() (string, error) {
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

// removeToken deletes the token file if it still holds this server's token.
func removeToken(path, token string) {
	if b, err := os.ReadFile(path); err == nil && strings.TrimSpace(string(b)) == token {
		os.Remove(path)
	}
}
