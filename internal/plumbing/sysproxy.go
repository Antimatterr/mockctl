package plumbing

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"golang.org/x/term"
	"net"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// ProxySetting is one protocol's proxy on one macOS network service.
type ProxySetting struct {
	Enabled bool   `json:"enabled"`
	Server  string `json:"server"`
	Port    int    `json:"port"`
}

func (p ProxySetting) String() string {
	if !p.Enabled {
		return "direct"
	}
	return fmt.Sprintf("%s:%d", p.Server, p.Port)
}

// ServiceProxy is the HTTP and HTTPS proxy of a network service (Wi-Fi, …).
type ServiceProxy struct {
	Service string       `json:"service"`
	Web     ProxySetting `json:"web"`
	Secure  ProxySetting `json:"secure"`
}

// NetworkServices lists the enabled macOS network services.
func NetworkServices() ([]string, error) {
	out, err := exec.Command("networksetup", "-listallnetworkservices").Output()
	if err != nil {
		return nil, fmt.Errorf("networksetup -listallnetworkservices: %v", err)
	}
	return parseServices(string(out)), nil
}

// ProxyServices lists the enabled network services that mock may point at
// itself: those on a real interface (Wi-Fi, Ethernet, …). VPN services, which
// have none, are left alone: a VPN client must reach its gateway unchanged.
func ProxyServices() ([]string, error) {
	out, err := exec.Command("networksetup", "-listnetworkserviceorder").Output()
	if err != nil {
		return nil, fmt.Errorf("networksetup -listnetworkserviceorder: %v", err)
	}
	return parseServiceOrder(string(out)), nil
}

var (
	serviceLine = regexp.MustCompile(`^\((\d+|\*)\) (.+)$`)
	deviceLine  = regexp.MustCompile(`^\(Hardware Port: .*, Device: (.*)\)$`)
)

func parseServiceOrder(out string) []string {
	var list []string
	name := ""
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if m := serviceLine.FindStringSubmatch(line); m != nil {
			name = m[2]
			if m[1] == "*" { // disabled
				name = ""
			}
		} else if m := deviceLine.FindStringSubmatch(line); m != nil && name != "" {
			if strings.TrimSpace(m[1]) != "" {
				list = append(list, name)
			}
			name = ""
		}
	}
	return list
}

func parseServices(out string) []string {
	var list []string
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "*") || strings.HasPrefix(line, "An asterisk") {
			continue
		}
		list = append(list, line)
	}
	return list
}

func parseProxy(out string) ProxySetting {
	var p ProxySetting
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), ":")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		switch strings.TrimSpace(k) {
		case "Enabled":
			p.Enabled = v == "Yes"
		case "Server":
			p.Server = v
		case "Port":
			p.Port, _ = strconv.Atoi(v)
		}
	}
	return p
}

func GetServiceProxy(service string) (ServiceProxy, error) {
	sp := ServiceProxy{Service: service}
	for _, x := range []struct {
		flag string
		dst  *ProxySetting
	}{{"-getwebproxy", &sp.Web}, {"-getsecurewebproxy", &sp.Secure}} {
		out, err := exec.Command("networksetup", x.flag, service).CombinedOutput()
		if err != nil || strings.Contains(string(out), "Error") {
			return sp, fmt.Errorf("%s %q: %s", x.flag, service, strings.TrimSpace(string(out)))
		}
		*x.dst = parseProxy(string(out))
	}
	return sp, nil
}

// networksetup runs a changing networksetup command. macOS may require
// admin rights for that; then it is re-run with them: through sudo, which
// asks for the password in the terminal, or (with no terminal, as in mock
// serve when the dashboard asks) through macOS's own password dialog.
func networksetup(args ...string) error {
	out, err := exec.Command("networksetup", args...).CombinedOutput()
	if err == nil && !strings.Contains(string(out), "Error") {
		return nil
	}
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return networksetupAsAdmin(args, strings.TrimSpace(string(out)))
	}
	cmd := exec.Command("sudo", append([]string{"-p", "Password to change the macOS proxy settings: ", "networksetup"}, args...)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if serr := cmd.Run(); serr != nil {
		return fmt.Errorf("networksetup %s: %s (sudo: %v)", strings.Join(args, " "), strings.TrimSpace(string(out)), serr)
	}
	return nil
}

// networksetupAsAdmin runs networksetup as an administrator through macOS's
// password dialog (osascript's "with administrator privileges").
func networksetupAsAdmin(args []string, firstErr string) error {
	script := "do shell script " + appleString(shellCommand(append([]string{"/usr/sbin/networksetup"}, args...))) +
		" with administrator privileges with prompt " + appleString("mock wants to change the macOS proxy settings.")
	out, err := exec.Command("osascript", "-e", script).CombinedOutput()
	switch {
	case err == nil:
		return nil
	case strings.Contains(string(out), "-128"): // User canceled.
		return fmt.Errorf("macOS asked for an administrator password to change the proxy, and it was cancelled")
	}
	return fmt.Errorf("networksetup %s: %s (as administrator: %s)", strings.Join(args, " "), firstErr, strings.TrimSpace(string(out)))
}

// shellCommand quotes each argument for /bin/sh.
func shellCommand(args []string) string {
	q := make([]string, len(args))
	for i, a := range args {
		q[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
	}
	return strings.Join(q, " ")
}

// appleString is s as an AppleScript string literal.
func appleString(s string) string {
	return `"` + strings.ReplaceAll(strings.ReplaceAll(s, `\`, `\\`), `"`, `\"`) + `"`
}

func setProxy(service, flag, stateFlag string, p ProxySetting) error {
	if p.Enabled {
		return networksetup(flag, service, p.Server, strconv.Itoa(p.Port))
	}
	return networksetup(stateFlag, service, "off")
}

func applyServiceProxy(sp ServiceProxy) error {
	if err := setProxy(sp.Service, "-setwebproxy", "-setwebproxystate", sp.Web); err != nil {
		return err
	}
	return setProxy(sp.Service, "-setsecurewebproxy", "-setsecurewebproxystate", sp.Secure)
}

type proxyBackup struct {
	Saved    time.Time      `json:"saved"`
	Services []ServiceProxy `json:"services"`
}

// WebChoice says where plain-HTTP traffic goes while macOS sends HTTPS to a
// proxy. Plain HTTP is readable and changeable by whatever holds the proxy
// port, so by default it does not go to mock.
type WebChoice int

const (
	// WebDefault keeps plain HTTP going to the proxy if it already does (it was
	// asked for); otherwise it goes direct, or to the proxy set before mock if
	// that was a real one, such as a company proxy.
	WebDefault WebChoice = iota
	WebOn                // plain HTTP goes to the proxy too
	WebOff               // plain HTTP goes direct (or to the proxy set before mock)
)

// serviceTarget is the proxy setting one network service should get. saved
// is what it had before mock first changed it.
func serviceTarget(cur, saved ServiceProxy, want ProxySetting, web WebChoice) ServiceProxy {
	next := ServiceProxy{Service: cur.Service, Secure: want}
	switch {
	case web == WebOn || (web == WebDefault && cur.Web == want):
		next.Web = want
	case saved.Web.Enabled && !loopback(saved.Web.Server):
		next.Web = saved.Web // a local one was Charles or mock, never the user's own
	}
	return next
}

// usable is p, or direct when p can't carry traffic: mock's own address (it
// is being turned off) or a proxy on this Mac that nothing listens on, such
// as Charles's 127.0.0.1:8888 after Charles quit.
func usable(p, mock ProxySetting) ProxySetting {
	if !p.Enabled || !loopback(p.Server) {
		return p
	}
	if p.Port == mock.Port || !listening(p) {
		return ProxySetting{}
	}
	return p
}

func listening(p ProxySetting) bool {
	c, err := net.DialTimeout("tcp", net.JoinHostPort(p.Server, strconv.Itoa(p.Port)), 300*time.Millisecond)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

func loopback(host string) bool {
	ip := net.ParseIP(host)
	return strings.EqualFold(host, "localhost") || (ip != nil && ip.IsLoopback())
}

func describeChange(cur, next ServiceProxy) string {
	var parts []string
	if next.Secure != cur.Secure {
		parts = append(parts, fmt.Sprintf("HTTPS → %s (was %s)", next.Secure, cur.Secure))
	}
	if next.Web != cur.Web {
		parts = append(parts, fmt.Sprintf("plain HTTP → %s (was %s)", next.Web, cur.Web))
	}
	return cur.Service + ": " + strings.Join(parts, ", ")
}

type proxyChange struct{ cur, next ServiceProxy }

// planMacOSProxy works out what pointing macOS's HTTPS proxy at host:port
// would change, using the settings saved in backupPath (if any) as the ones
// from before mock.
func planMacOSProxy(host string, port int, web WebChoice, backupPath string) (proxyBackup, []proxyChange, error) {
	var backup proxyBackup
	services, err := ProxyServices()
	if err != nil {
		return backup, nil, err
	}
	if backupPath != "" {
		if data, err := os.ReadFile(backupPath); err == nil {
			json.Unmarshal(data, &backup) // keep the oldest saved settings
		}
	}
	want := ProxySetting{Enabled: true, Server: host, Port: port}
	var changes []proxyChange
	for _, svc := range services {
		cur, err := GetServiceProxy(svc)
		if err != nil {
			continue // e.g. a VPN service type without proxy settings
		}
		saved := cur
		for _, s := range backup.Services {
			if s.Service == svc {
				saved = s
			}
		}
		if next := serviceTarget(cur, saved, want, web); next != cur {
			changes = append(changes, proxyChange{cur, next})
		}
	}
	return backup, changes, nil
}

// PlanMacOSProxy describes what PointMacOSAt would change.
func PlanMacOSProxy(host string, port int, web WebChoice, backupPath string) ([]string, error) {
	_, changes, err := planMacOSProxy(host, port, web, backupPath)
	var plan []string
	for _, c := range changes {
		plan = append(plan, describeChange(c.cur, c.next))
	}
	return plan, err
}

// PointMacOSAt sends the HTTPS traffic of every enabled network service to
// host:port, and plain HTTP as web says. If backupPath is set, the settings in
// place before the first change are saved there for RestoreMacOSProxy. It
// returns what changed.
func PointMacOSAt(host string, port int, web WebChoice, backupPath string) ([]string, error) {
	backup, changes, err := planMacOSProxy(host, port, web, backupPath)
	if err != nil {
		return nil, err
	}
	var changed, failed []string
	want := ProxySetting{Enabled: true, Server: host, Port: port}
	for _, c := range changes {
		if backupPath != "" && !hasService(backup.Services, c.cur.Service) {
			// Never save mock itself, or a dead local proxy, as the setting to go back to.
			backup.Services = append(backup.Services, ServiceProxy{Service: c.cur.Service, Web: usable(c.cur.Web, want), Secure: usable(c.cur.Secure, want)})
		}
		if err := applyServiceProxy(c.next); err != nil {
			failed = append(failed, fmt.Sprintf("%s: %v", c.cur.Service, err))
			continue
		}
		changed = append(changed, describeChange(c.cur, c.next))
	}
	if backupPath != "" && len(backup.Services) > 0 {
		if backup.Saved.IsZero() {
			backup.Saved = time.Now()
		}
		data, _ := json.MarshalIndent(backup, "", "  ")
		if err := os.WriteFile(backupPath, data, 0o600); err != nil {
			return changed, err
		}
	}
	if len(failed) > 0 {
		return changed, errors.New(strings.Join(failed, "; "))
	}
	return changed, nil
}

// MacOSProxyOff stops macOS sending traffic to mock (at mock): every network
// service gets back the setting saved by PointMacOSAt, if there is one.
// Whatever happens, afterwards no service points at mock or at a proxy on
// this Mac that nothing listens on: those go direct. The backup is removed
// once everything worked. It returns what changed.
func MacOSProxyOff(backupPath string, mock ProxySetting) ([]string, error) {
	services, err := NetworkServices() // VPN services too, to clean up older versions' changes
	if err != nil {
		return nil, err
	}
	var backup proxyBackup
	if data, err := os.ReadFile(backupPath); err == nil {
		if err := json.Unmarshal(data, &backup); err != nil {
			return nil, fmt.Errorf("%s: %v", backupPath, err)
		}
	}
	var changed, failed []string
	for _, svc := range services {
		cur, err := GetServiceProxy(svc)
		if err != nil {
			continue
		}
		next := cur
		for _, s := range backup.Services {
			if s.Service == svc {
				next = s
			}
		}
		next.Web, next.Secure = usable(next.Web, mock), usable(next.Secure, mock)
		if next == cur {
			continue
		}
		if err := applyServiceProxy(next); err != nil {
			failed = append(failed, fmt.Sprintf("%s: %v", svc, err))
			continue
		}
		changed = append(changed, describeChange(cur, next))
	}
	if len(failed) > 0 {
		return changed, errors.New(strings.Join(failed, "; "))
	}
	if err := os.Remove(backupPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return changed, err
	}
	return changed, nil
}

func hasService(list []ServiceProxy, svc string) bool {
	for _, s := range list {
		if s.Service == svc {
			return true
		}
	}
	return false
}

// systemProxy reports where macOS currently sends traffic of a kind ("HTTP"
// or "HTTPS"), as resolved for the primary network service, e.g.
// "127.0.0.1:8888". It returns "" when that traffic goes direct.
func systemProxy(kind string) string {
	return proxyFrom(scutilProxy(), kind)
}

// SystemProxies reports where macOS sends HTTPS and plain-HTTP traffic
// ("" = direct), with one call to scutil.
func SystemProxies() (https, http string) {
	vals := scutilProxy()
	return proxyFrom(vals, "HTTPS"), proxyFrom(vals, "HTTP")
}

func scutilProxy() map[string]string {
	vals := map[string]string{}
	out, err := exec.Command("scutil", "--proxy").Output()
	if err != nil {
		return vals
	}
	sc := bufio.NewScanner(strings.NewReader(string(out)))
	for sc.Scan() {
		if k, v, ok := strings.Cut(sc.Text(), ":"); ok {
			vals[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	return vals
}

func proxyFrom(vals map[string]string, kind string) string {
	if vals[kind+"Enable"] != "1" {
		return ""
	}
	return vals[kind+"Proxy"] + ":" + vals[kind+"Port"]
}

// SystemHTTPSProxy reports where macOS sends HTTPS traffic ("" = direct).
func SystemHTTPSProxy() string { return systemProxy("HTTPS") }

// SystemHTTPProxy reports where macOS sends plain-HTTP traffic ("" = direct).
func SystemHTTPProxy() string { return systemProxy("HTTP") }
