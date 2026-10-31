package client

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func tokenRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "state"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "state", "token"), []byte("secret-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return root
}

// Whatever answers on the API address must not be able to send the CLI, and
// its token, somewhere else: Go would forward X-Mock-Token along a redirect.
func TestTokenNeverFollowsARedirect(t *testing.T) {
	var leaked atomic.Bool
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Mock-Token") != "" {
			leaked.Store(true)
		}
	}))
	defer elsewhere.Close()
	squatter := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, elsewhere.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	defer squatter.Close()

	c, err := New(tokenRoot(t), squatter.URL, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Get("/api/status", nil); err == nil {
		t.Error("a redirect must be an error, not followed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := c.Stream(ctx, func(Event) {}); err == nil {
		t.Error("a redirected event stream must be an error")
	}
	if leaked.Load() {
		t.Fatal("the API token followed a redirect to another server")
	}
}

// The token goes only to this machine, unless the caller allows otherwise.
func TestTokenOnlyGoesToThisMachine(t *testing.T) {
	root := tokenRoot(t)
	for _, c := range []struct {
		base string
		ok   bool
	}{
		{"http://127.0.0.1:8890", true},
		{"http://localhost:8890/", true},
		{"http://LOCALHOST:8890", true},
		{"http://[::1]:8890", true},
		{"http://127.0.0.2:18890", true},
		{"http://evil.example:8890", false},
		{"http://192.168.1.20:8890", false},
		{"http://127.0.0.1.evil.example:8890", false},
		{"http://localhost.evil.example:8890", false},
		{"http://user@evil.example:8890", false},
		{"http://0.0.0.0:8890", false},
		{"ftp://127.0.0.1:8890", false},
		{"127.0.0.1:8890", false},
		{"", false},
	} {
		if _, err := New(root, c.base, false); (err == nil) != c.ok {
			t.Errorf("New(%q): err = %v, want ok = %v", c.base, err, c.ok)
		}
	}
	if _, err := New(root, "http://evil.example:8890", false); !errors.Is(err, ErrRemote) {
		t.Errorf("remote address: err = %v, want ErrRemote", err)
	}
	if _, err := New(root, "http://evil.example:8890", true); err != nil {
		t.Errorf("remote address with allowRemote: %v", err)
	}
}
