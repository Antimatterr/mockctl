package main

import (
	"fmt"
	"net"
	"net/url"
	"strconv"
	"time"

	"github.com/Antimatterr/mockctl/internal/plumbing"
)

// portTaken reports whether something accepts connections on addr.
func portTaken(addr string) bool {
	c, err := net.DialTimeout("tcp", addr, 300*time.Millisecond)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

// portsHeldText describes who holds the ports of a running mock serve.
func portsHeldText(heldBy string) string {
	if heldBy == "launchd" {
		return "held by launchd (they stay taken if mock crashes)"
	}
	return "held by mock itself: if it crashes, another program could take them; `mock setup agent` lets launchd hold them"
}

// portWarnings says who has mock's ports while mock serve isn't answering:
// launchd (mock is restarting) or another program, which then receives the
// traffic that macOS or Charles sends there.
func portWarnings() []string {
	host, port := mockProxy()
	proxyAddr := net.JoinHostPort(host, strconv.Itoa(port))
	controlAddr := defaultControlAddr
	if base, _ := apiBase(); base != "" {
		if u, err := url.Parse(base); err == nil && u.Host != "" {
			controlAddr = u.Host
		}
	}
	held := plumbing.AgentHoldsPorts()
	var out []string
	for _, p := range []struct{ what, addr string }{{"proxy", proxyAddr}, {"dashboard", controlAddr}} {
		if !portTaken(p.addr) {
			continue
		}
		if held {
			out = append(out, fmt.Sprintf("%s port %s is held by launchd: mock serve is restarting or failing to start (see %s)",
				p.what, p.addr, statePath("logs/serve.log")))
			continue
		}
		_, ps, _ := net.SplitHostPort(p.addr)
		n, _ := strconv.Atoi(ps)
		msg := fmt.Sprintf("%s port %s is taken by %s", p.what, p.addr,
			orText(plumbing.PortHolder(n), "a program you can't see (another user's or the system's)"))
		if p.what == "proxy" && trafficGoesTo(host, port) {
			msg += ": your web traffic goes to it"
		}
		out = append(out, msg)
	}
	return out
}

// trafficGoesTo reports whether macOS or Charles sends traffic to host:port.
func trafficGoesTo(host string, port int) bool {
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	if plumbing.SystemHTTPSProxy() == addr || plumbing.SystemHTTPProxy() == addr {
		return true
	}
	cs, err := plumbing.ReadCharles(plumbing.CharlesConfigPath())
	return err == nil && cs.PointsAt(host, port)
}
