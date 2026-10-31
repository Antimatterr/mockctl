package plumbing

import (
	"crypto/sha1"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func loginKeychain() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "Keychains", "login.keychain-db")
}

// CATrusted reports whether macOS trusts the CA (it is in a keychain with
// trust settings that allow it).
func CATrusted(ca *x509.Certificate) bool {
	_, err := ca.Verify(x509.VerifyOptions{})
	return err == nil
}

// WriteCACert writes the CA's public certificate (no private key) as PEM.
func WriteCACert(ca *x509.Certificate, path string) error {
	return os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.Raw}), 0o600)
}

// TrustCA adds the certificate to the login keychain as a trusted root for
// TLS only (not e-mail, code signing, VPN, …). macOS asks for the user's
// password (or Touch ID) to change trust settings.
func TrustCA(certPath string) error {
	cmd := exec.Command("security", "add-trusted-cert", "-r", "trustRoot", "-p", "ssl", "-k", loginKeychain(), certPath)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("security add-trusted-cert: %v", err)
	}
	return nil
}

// UntrustCA removes the certificate's trust settings and deletes it from the
// login keychain.
func UntrustCA(ca *x509.Certificate, certPath string) error {
	rm := exec.Command("security", "remove-trusted-cert", certPath)
	rm.Stdin, rm.Stdout, rm.Stderr = os.Stdin, os.Stdout, os.Stderr
	rm.Run() // fine if it had no trust settings
	sum := sha1.Sum(ca.Raw)
	out, err := exec.Command("security", "delete-certificate", "-Z", strings.ToUpper(hex.EncodeToString(sum[:])), loginKeychain()).CombinedOutput()
	if err != nil && !strings.Contains(string(out), "could not be found") {
		return fmt.Errorf("security delete-certificate: %s", strings.TrimSpace(string(out)))
	}
	return nil
}
