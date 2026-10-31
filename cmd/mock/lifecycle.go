package main

import (
	"fmt"
	"net"
	"net/url"
	"os/exec"
	"strconv"
	"strings"

	"github.com/Antimatterr/mockctl/internal/plumbing"
)

// openDashboard opens the dashboard in the browser, signed in with a
// one-time link (dev: the hot-reload server instead).
func openDashboard(dev bool) error {
	c, err := api()
	if err != nil {
		return err
	}
	var out struct {
		URL string `json:"url"`
	}
	if err := c.Post("/api/login-code", nil, &out); err != nil {
		return err
	}
	base, _ := apiBase()
	if dev {
		base = devServer
	}
	u, err := url.Parse(base)
	if err != nil {
		return err
	}
	return exec.Command("open", u.ResolveReference(&url.URL{Path: "/login", RawQuery: strings.TrimPrefix(out.URL, "/login?")}).String()).Run()
}

// before is what a restart must know about the running mock serve: where
// traffic goes to it, and whether a dashboard is open.
type before struct {
	host      string
	port      int
	dashboard bool
}

func beforeRestart() before {
	host, port := mockProxy()
	st, ok := serveStatus()
	return before{host: host, port: port, dashboard: ok && st.Dashboards > 0}
}

// afterRestart finishes a restart or reinstall. If mock serve didn't come
// back while macOS still sends traffic to it, the macOS proxy is turned off
// so browsing keeps working. If a dashboard was open, a signed-in one opens
// again (a restart signs every dashboard out).
func afterRestart(b before, err error) error {
	if err != nil {
		return failSafe(err, b.host, b.port)
	}
	if b.dashboard {
		fmt.Println("opening the dashboard again (the restart signed it out)")
		if err := openDashboard(false); err != nil {
			fmt.Println("  couldn't: run `mock open`:", err)
		}
	}
	return nil
}

// restartServe restarts the background mock serve, safely (see afterRestart).
func restartServe() error {
	b := beforeRestart()
	if err := checkKeyAccess(); err != nil {
		return err
	}
	if err := plumbing.RestartAgent(); err != nil {
		return afterRestart(b, err)
	}
	return afterRestart(b, waitForServe())
}

// failSafe handles mock serve not running after a change: traffic that macOS
// sends to it would fail, so the macOS proxy goes off; Charles, if it
// forwards to mock, is only reported (changing it quits Charles).
func failSafe(err error, host string, port int) error {
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	if plumbing.SystemHTTPSProxy() == addr || plumbing.SystemHTTPProxy() == addr {
		fmt.Println("\nmock serve isn't running, and macOS sends your traffic to it: turning the macOS proxy off so browsing keeps working")
		if offErr := proxyOff(); offErr != nil {
			return fmt.Errorf("%v\nturning the macOS proxy off failed too (%v): run `mock setup proxy --off`", err, offErr)
		}
		return fmt.Errorf("%v\nThe macOS proxy is off now. Once mock runs again (see %s), turn it on with `mock setup proxy --on`",
			err, statePath("logs/serve.log"))
	}
	if trafficGoesTo(host, port) {
		return fmt.Errorf("%v\nCharles still forwards traffic to mock at %s, which isn't running: fix mock (see %s), or `mock setup charles --disable`",
			err, addr, statePath("logs/serve.log"))
	}
	return err
}
