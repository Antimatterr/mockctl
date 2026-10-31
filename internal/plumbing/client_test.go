package plumbing

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConnectionClientNamesTheCallingProgram(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	client, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	server, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()

	chain, path := ConnectionClient(server.RemoteAddr().String(), 3)
	self, _ := os.Executable()
	if want := fmt.Sprintf("%s (pid %d)", filepath.Base(self), os.Getpid()); !strings.HasPrefix(chain, want) {
		t.Errorf("chain = %q, want it to start with %q", chain, want)
	}
	if !strings.Contains(chain, " ← ") {
		t.Errorf("chain = %q, want the parent program too", chain)
	}
	if filepath.Base(path) != filepath.Base(self) {
		t.Errorf("path = %q, want this test binary", path)
	}
	if c, _ := ConnectionClient("192.0.2.1:1234", 3); c != "" {
		t.Errorf("a non-local address gave %q", c)
	}
}
