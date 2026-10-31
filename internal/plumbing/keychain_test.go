//go:build darwin

package plumbing

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"testing"
)

// Uses the real login keychain (it adds a key and removes it again), so it
// runs only when asked: MOCKCTL_KEYCHAIN_TEST=1 go test ./internal/plumbing -run Keychain
func TestKeychainKey(t *testing.T) {
	if os.Getenv("MOCKCTL_KEYCHAIN_TEST") == "" {
		t.Skip("set MOCKCTL_KEYCHAIN_TEST=1 to use the real login keychain")
	}
	tag := fmt.Sprintf("com.mockctl.test.%d", os.Getpid())
	t.Cleanup(func() { DeleteKeychainKey(tag) })

	k, err := NewKeychainKey(tag, "mockctl test key (safe to delete)")
	if err != nil {
		t.Fatal(err)
	}
	// macOS lets the program that made a login-keychain key read it out;
	// truly non-extractable keys need an entitled, Developer ID–signed app.
	// Other programs must get past the item's access list (a macOS prompt).
	t.Logf("key readable by the program that made it: %v", k.Extractable())
	digest := sha256.Sum256([]byte("hello"))
	sig, err := k.Sign(rand.Reader, digest[:], crypto.SHA256)
	if err != nil {
		t.Fatal(err)
	}
	if !ecdsa.VerifyASN1(k.Public().(*ecdsa.PublicKey), digest[:], sig) {
		t.Fatal("the signature does not verify")
	}
	found, err := KeychainKey(tag)
	if err != nil || !found.Public().(*ecdsa.PublicKey).Equal(k.Public()) {
		t.Fatalf("finding the key again: %v", err)
	}
	cert, err := createCACert("mockctl test CA", found)
	if err != nil {
		t.Fatal(err)
	}
	if err := cert.CheckSignatureFrom(cert); err != nil {
		t.Fatalf("CA certificate signed through the Keychain does not verify: %v", err)
	}
	if err := DeleteKeychainKey(tag); err != nil {
		t.Fatal(err)
	}
	if _, err := KeychainKey(tag); !errors.Is(err, ErrNoKeychainKey) {
		t.Fatalf("after delete: %v", err)
	}
}

// Checks the real CA key of the main install: a program other than mock (this
// test) must not be able to use it unnoticed. macOS shows a dialog; answer
// Deny. Run it only on purpose:
//
//	MOCKCTL_KEYCHAIN_GUARD_TEST=1 go test ./internal/plumbing -run KeychainCAKey -v
func TestKeychainCAKeyNeedsPermission(t *testing.T) {
	if os.Getenv("MOCKCTL_KEYCHAIN_GUARD_TEST") == "" {
		t.Skip("set MOCKCTL_KEYCHAIN_GUARD_TEST=1, then answer Deny in the macOS dialog")
	}
	k, err := KeychainKey(CAKeyTag)
	if err != nil {
		t.Fatalf("no CA key in the Keychain (run `mock setup ca --new` first): %v", err)
	}
	digest := sha256.Sum256([]byte("another program"))
	if _, err := k.Sign(rand.Reader, digest[:], crypto.SHA256); err == nil {
		t.Fatal("another program signed with mock's CA key without being stopped")
	} else {
		t.Logf("stopped, as it should be: %v", err)
	}
}
