package plumbing

import (
	"net"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestParseServices(t *testing.T) {
	out := "An asterisk (*) denotes that a network service is disabled.\nUSB 10/100/1000 LAN\n*Thunderbolt Bridge\nWi-Fi\n\nvpn.example.com/\n"
	if got, want := parseServices(out), []string{"USB 10/100/1000 LAN", "Wi-Fi", "vpn.example.com/"}; !reflect.DeepEqual(got, want) {
		t.Errorf("services = %q, want %q", got, want)
	}
}

func TestParseProxy(t *testing.T) {
	on := parseProxy("Enabled: Yes\nServer: 127.0.0.1\nPort: 8888\nAuthenticated Proxy Enabled: 0\n")
	if on != (ProxySetting{Enabled: true, Server: "127.0.0.1", Port: 8888}) || on.String() != "127.0.0.1:8888" {
		t.Errorf("on = %+v", on)
	}
	off := parseProxy("Enabled: No\nServer: \nPort: 0\n")
	if off.Enabled || off.String() != "direct" {
		t.Errorf("off = %+v", off)
	}
}

func TestServiceTarget(t *testing.T) {
	mock := ProxySetting{Enabled: true, Server: "127.0.0.1", Port: 8899}
	charles := ProxySetting{Enabled: true, Server: "127.0.0.1", Port: 8888}
	company := ProxySetting{Enabled: true, Server: "proxy.corp.example", Port: 3128}
	direct := ProxySetting{}
	svc := func(web, secure ProxySetting) ServiceProxy {
		return ServiceProxy{Service: "Wi-Fi", Web: web, Secure: secure}
	}
	for _, c := range []struct {
		name       string
		cur, saved ServiceProxy
		web        WebChoice
		want       ProxySetting // plain HTTP afterwards; HTTPS always goes to mock
	}{
		{"fresh setup: plain HTTP stays direct", svc(direct, direct), svc(direct, direct), WebDefault, direct},
		{"a company proxy keeps plain HTTP", svc(company, company), svc(company, company), WebDefault, company},
		{"plain HTTP already sent to mock stays", svc(mock, mock), svc(direct, direct), WebDefault, mock},
		{"--http on", svc(direct, mock), svc(direct, direct), WebOn, mock},
		{"--http off goes back to direct", svc(mock, mock), svc(direct, direct), WebOff, direct},
		{"--http off goes back to the company proxy", svc(mock, mock), svc(company, company), WebOff, company},
		{"leaving Charles mode never keeps Charles", svc(charles, charles), svc(charles, charles), WebDefault, direct},
	} {
		got := serviceTarget(c.cur, c.saved, mock, c.web)
		if got.Secure != mock || got.Web != c.want || got.Service != "Wi-Fi" {
			t.Errorf("%s: got http %s, https %s; want http %s", c.name, got.Web, got.Secure, c.want)
		}
	}
}

// The shape of real output from a Mac with a VPN app installed.
const serviceOrder = `An asterisk (*) denotes that a network service is disabled.
(1) USB 10/100/1000 LAN
(Hardware Port: USB 10/100/1000 LAN, Device: en7)

(2) Thunderbolt Bridge
(Hardware Port: Thunderbolt Bridge, Device: bridge0)

(3) Wi-Fi
(Hardware Port: Wi-Fi, Device: en0)

(*) Old Ethernet
(Hardware Port: Ethernet, Device: en9)

(4) iPhone USB
(Hardware Port: iPhone USB, Device: en8)

(5) vpn.example.com
(Hardware Port: com.example.vpn.app, Device: )

(6) vpn.example.com/
(Hardware Port: com.example.vpn.app, Device: )

(7) corp-vpn
(Hardware Port: com.example.vpnclient.app, Device: )
`

func TestProxyServicesSkipVPNsAndDisabled(t *testing.T) {
	got := parseServiceOrder(serviceOrder)
	if want := []string{"USB 10/100/1000 LAN", "Thunderbolt Bridge", "Wi-Fi", "iPhone USB"}; !reflect.DeepEqual(got, want) {
		t.Errorf("services = %q, want %q", got, want)
	}
}

func TestUsableDropsMockAndDeadLocalProxies(t *testing.T) {
	alive, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer alive.Close()
	dead, _ := net.Listen("tcp", "127.0.0.1:0")
	deadPort := dead.Addr().(*net.TCPAddr).Port
	dead.Close()

	mock := ProxySetting{Enabled: true, Server: "127.0.0.1", Port: 8899}
	local := func(port int) ProxySetting { return ProxySetting{Enabled: true, Server: "127.0.0.1", Port: port} }
	company := ProxySetting{Enabled: true, Server: "proxy.corp.example", Port: 3128}
	for _, c := range []struct {
		name    string
		in, out ProxySetting
	}{
		{"direct stays direct", ProxySetting{}, ProxySetting{}},
		{"a company proxy is kept", company, company},
		{"mock itself goes direct", mock, ProxySetting{}},
		{"mock via localhost goes direct", ProxySetting{Enabled: true, Server: "localhost", Port: 8899}, ProxySetting{}},
		{"a local proxy that answers (Charles running) is kept", local(alive.Addr().(*net.TCPAddr).Port), local(alive.Addr().(*net.TCPAddr).Port)},
		{"a local proxy nothing answers on (Charles closed) goes direct", local(deadPort), ProxySetting{}},
	} {
		if got := usable(c.in, mock); got != c.out {
			t.Errorf("%s: usable(%s) = %s, want %s", c.name, c.in, got, c.out)
		}
	}
}

// Arguments reach networksetup unchanged through the shell and AppleScript
// quoting of the password-dialog path, whatever a service is called.
func TestAdminQuoting(t *testing.T) {
	args := []string{"-setsecurewebproxy", `USB "LAN" it's \1 $HOME`, "127.0.0.1", "8899"}
	// The shell splits the command back into the same arguments.
	out, err := exec.Command("sh", "-c", `printf '%s\n' `+shellCommand(args)).Output()
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Split(strings.TrimSuffix(string(out), "\n"), "\n"); !slices.Equal(got, args) {
		t.Errorf("shell gave %q, want %q", got, args)
	}
	// AppleScript reads the string literal back as the same text.
	cmd := shellCommand(args)
	out, err = exec.Command("osascript", "-e", "return "+appleString(cmd)).Output()
	if err != nil {
		t.Fatalf("osascript: %v", err)
	}
	if got := strings.TrimSuffix(string(out), "\n"); got != cmd {
		t.Errorf("AppleScript gave %q, want %q", got, cmd)
	}
}
