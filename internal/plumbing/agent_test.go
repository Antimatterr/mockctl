package plumbing

import (
	"bytes"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestPlistDeclaresSockets(t *testing.T) {
	plist, err := renderPlist([]string{"/bin/mock", "serve", "--root", "/r & d"}, "/r/serve.log", []AgentSocket{
		{"proxy", "127.0.0.1", "8899"}, {"control", "127.0.0.1", "8890"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"<key>Sockets</key>", "<key>proxy</key>", "<string>8899</string>", "<key>control</key>", "<string>8890</string>", "/r &amp; d"} {
		if !strings.Contains(string(plist), want) {
			t.Errorf("plist lacks %s:\n%s", want, plist)
		}
	}
	// macOS's own checker must accept it.
	lint := exec.Command("plutil", "-lint", "-")
	lint.Stdin = bytes.NewReader(plist)
	if out, err := lint.CombinedOutput(); err != nil {
		t.Fatalf("plutil -lint: %v: %s", err, out)
	}
}

func TestPortHolderNamesThisProcess(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	got := PortHolder(l.Addr().(*net.TCPAddr).Port)
	if want := fmt.Sprintf("(pid %d)", os.Getpid()); !strings.HasSuffix(got, want) {
		t.Errorf("PortHolder = %q, want something ending in %q", got, want)
	}
	l.Close()
	if got := PortHolder(l.Addr().(*net.TCPAddr).Port); got != "" {
		t.Errorf("free port: PortHolder = %q", got)
	}
}
