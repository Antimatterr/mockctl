package main

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Antimatterr/mockctl/internal/client"
)

func freeAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

// The API token exists only while mock serve runs: a new one each start,
// written once the ports are taken, and deleted on stop.
func TestServeTokenLifecycle(t *testing.T) {
	root := t.TempDir()
	saved := flagRoot
	t.Cleanup(func() { flagRoot = saved })
	flagRoot = root
	tokenPath := filepath.Join(root, "state", "token")
	o := serveOptions{proxyAddr: freeAddr(t), controlAddr: freeAddr(t), pauseTimeout: time.Minute}
	api := "http://" + o.controlAddr

	start := func() (stop func() error) {
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- serve(ctx, o) }()
		return func() error { cancel(); return <-done }
	}
	waitToken := func() string {
		t.Helper()
		for i := 0; i < 100; i++ {
			if b, err := os.ReadFile(tokenPath); err == nil {
				return strings.TrimSpace(string(b))
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatal("mock serve did not write a token")
		return ""
	}

	stop := start()
	first := waitToken()
	if fi, err := os.Stat(tokenPath); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("token file: %v %v, want mode 0600", fi.Mode(), err)
	}
	c, err := client.New(root, api, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Get("/api/status", nil); err != nil {
		t.Fatalf("the CLI cannot use the token: %v", err)
	}

	// A second mock serve started by accident fails, and the first keeps its token.
	if err := serve(context.Background(), o); err == nil {
		t.Fatal("a second mock serve on the same ports started")
	}
	if got := waitToken(); got != first {
		t.Fatal("a failed second mock serve replaced the running one's token")
	}

	if err := stop(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(tokenPath); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("token still on disk after mock serve stopped (%v)", err)
	}
	if _, err := client.New(root, api, false); err == nil || !strings.Contains(err.Error(), "isn't running") {
		t.Errorf("CLI with mock serve stopped: %v", err)
	}

	stop = start()
	if second := waitToken(); second == first {
		t.Error("a restart reused the old token")
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

func TestRemoveTokenOnlyRemovesItsOwn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token")
	os.WriteFile(path, []byte("newer-server\n"), 0o600)
	removeToken(path, "older-server")
	if _, err := os.Stat(path); err != nil {
		t.Fatal("removed a token that belongs to another mock serve")
	}
	removeToken(path, "newer-server")
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("did not remove its own token")
	}
	removeToken(path, "newer-server") // already gone: no error, no panic
}
