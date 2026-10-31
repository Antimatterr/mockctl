package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Antimatterr/mockctl/internal/client"
)

func TestAPIAddressMustBeThisMac(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "state"), 0o700)
	os.WriteFile(filepath.Join(root, "state", "token"), []byte("secret-token\n"), 0o600)
	savedRoot, savedAPI, savedAllow := flagRoot, flagAPI, flagAllowRemoteAPI
	t.Cleanup(func() { flagRoot, flagAPI, flagAllowRemoteAPI = savedRoot, savedAPI, savedAllow })
	flagRoot, flagAPI, flagAllowRemoteAPI = root, defaultAPI, false

	t.Setenv("MOCKCTL_API", "http://evil.example:8890") // e.g. from a cloned project's .env file
	if _, err := api(); err == nil || !strings.Contains(err.Error(), "MOCKCTL_API") || !errors.Is(err, client.ErrRemote) {
		t.Fatalf("planted MOCKCTL_API: err = %v", err)
	}
	t.Setenv("MOCKCTL_API", "")
	flagAPI = "http://evil.example:8890"
	if _, err := api(); err == nil || !strings.Contains(err.Error(), "--api") {
		t.Fatalf("remote --api: err = %v", err)
	}
	flagAllowRemoteAPI = true
	if _, err := api(); err != nil {
		t.Fatalf("remote --api with --allow-remote-api: %v", err)
	}
	flagAPI, flagAllowRemoteAPI = "http://127.0.0.1:18890", false
	if _, err := api(); err != nil {
		t.Fatalf("a dev server on this Mac: %v", err)
	}
}
