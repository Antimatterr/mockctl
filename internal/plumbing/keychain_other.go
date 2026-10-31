//go:build !darwin

package plumbing

import (
	"crypto"
	"errors"
	"io"
)

// ErrNoKeychainKey means the Keychain holds no key with that tag.
var ErrNoKeychainKey = errors.New("no such key in the Keychain")

var errNoKeychain = errors.New("the Keychain exists only on macOS")

// KeychainSigner exists only on macOS.
type KeychainSigner struct{}

func NewKeychainKey(string, string) (*KeychainSigner, error) { return nil, errNoKeychain }
func KeychainKey(string) (*KeychainSigner, error)            { return nil, errNoKeychain }
func DeleteKeychainKey(string) error                         { return nil }
func (*KeychainSigner) Public() crypto.PublicKey             { return nil }
func (*KeychainSigner) Sign(io.Reader, []byte, crypto.SignerOpts) ([]byte, error) {
	return nil, errNoKeychain
}
func (*KeychainSigner) Extractable() bool { return false }
