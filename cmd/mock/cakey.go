package main

import (
	"crypto"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"fmt"
	"os"
	"path/filepath"

	"github.com/Antimatterr/mockctl/internal/plumbing"
)

// loadCACert reads mock's CA certificate only. Commands that show or trust
// the CA must not touch its private key, which may be in the Keychain.
func loadCACert(path string) (tls.Certificate, error) {
	cert, err := plumbing.LoadCACert(path)
	return tls.Certificate{Leaf: cert}, err
}

// mainRoot reports whether mock works on the usual data folder rather than a
// test server's --root. Only the main install keeps its CA key in the
// Keychain; a test server's throwaway CA keeps its key in its own folder.
func mainRoot() bool {
	home, _ := os.UserHomeDir()
	r := rootDir()
	return r == filepath.Join(home, ".mockctl") || (defaultRoot != "" && r == defaultRoot)
}

// checkKeyAccess signs once with the CA key from this terminal. macOS lets
// only the mock that made the key use it freely; a new version of mock must
// be allowed, and it is better asked now, where you can answer, than later
// by the background service.
func checkKeyAccess() error {
	inKeychain, err := plumbing.CAKeyInKeychain(statePath("ca.pem"))
	if err != nil || !inKeychain {
		return nil // no CA yet, or its key is in a file
	}
	ca, err := plumbing.LoadCA(statePath("ca.pem"))
	if err != nil {
		return err
	}
	fmt.Println("checking that this mock may use its signing key in the Keychain (if macOS asks, choose Always Allow)")
	sum := sha256.Sum256([]byte("mockctl key check"))
	if _, err := ca.PrivateKey.(crypto.Signer).Sign(rand.Reader, sum[:], crypto.SHA256); err != nil {
		return fmt.Errorf("this mock may not use its signing key, so it couldn't decrypt anything: %v", err)
	}
	return nil
}

// caKeyText says where the CA's private key is.
func caKeyText() string {
	inKeychain, err := plumbing.CAKeyInKeychain(statePath("ca.pem"))
	switch {
	case err != nil:
		return ""
	case inKeychain:
		return "key in the Keychain"
	case !mainRoot():
		return "key in this test server's folder"
	}
	if ca, err := loadCACert(statePath("ca.pem")); err == nil && ca.Leaf.Subject.CommonName != "mockctl local CA" {
		return "key in a file (imported)"
	}
	return "key in a file any program running as you can read: `mock setup ca --new` moves it into the Keychain"
}
