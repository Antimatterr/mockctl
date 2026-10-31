// Package plumbing wires mockctl into the machine: the signing CA, the
// LaunchAgent that keeps `mock serve` running, and Charles's External Proxy
// setting.
package plumbing

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"time"

	"software.sslmate.com/src/go-pkcs12"
)

// caValidity is how long a generated CA lasts; `mock setup ca --new` renews it.
const caValidity = 2 * 365 * 24 * time.Hour

// CAKeyTag names the Keychain key of the main install's CA.
const CAKeyTag = "com.mockctl.ca"

// GenerateCA creates a self-signed CA certificate and key, both PEM-encoded.
// The CA may only issue TLS server certificates. (Throwaway CAs: tests and
// test servers. The main install keeps its key in the Keychain; see
// GenerateKeychainCA.)
func GenerateCA(commonName string) (certPEM, keyPEM []byte, err error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	cert, err := createCACert(commonName, key)
	if err != nil {
		return nil, nil, err
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw}),
		pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), nil
}

// GenerateKeychainCA creates a CA whose private key is made inside the
// Keychain and can never be read out, replacing any earlier one. Only the
// certificate is written to path.
func GenerateKeychainCA(path, commonName string) error {
	key, err := NewKeychainKey(CAKeyTag, "mockctl CA signing key")
	if err != nil {
		return err
	}
	cert, err := createCACert(commonName, key)
	if err != nil {
		return err
	}
	return WritePrivate(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw}))
}

// createCACert makes the self-signed CA certificate for key, which may be a
// Keychain key that signs without ever showing its bytes.
func createCACert(commonName string, key crypto.Signer) (*x509.Certificate, error) {
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return nil, err
	}
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: commonName, Organization: []string{"mockctl"}},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(caValidity),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, key.Public(), key)
	if err != nil {
		return nil, err
	}
	return x509.ParseCertificate(der)
}

// readCA reads a CA file: its certificate, and whether the file also holds
// the private key (otherwise the key is in the Keychain).
func readCA(path string) (data []byte, cert *x509.Certificate, keyInFile bool, err error) {
	if data, err = os.ReadFile(path); err != nil {
		return nil, nil, false, err
	}
	for rest := data; ; {
		var block *pem.Block
		if block, rest = pem.Decode(rest); block == nil {
			break
		}
		switch {
		case block.Type == "CERTIFICATE" && cert == nil:
			if cert, err = x509.ParseCertificate(block.Bytes); err != nil {
				return nil, nil, false, fmt.Errorf("%s: %v", path, err)
			}
		case strings.HasSuffix(block.Type, "PRIVATE KEY"):
			keyInFile = true
		}
	}
	if cert == nil {
		return nil, nil, false, fmt.Errorf("%s holds no certificate", path)
	}
	if !cert.IsCA {
		return nil, nil, false, fmt.Errorf("%s: certificate %q is not a CA", path, cert.Subject.CommonName)
	}
	return data, cert, keyInFile, nil
}

// LoadCACert reads only the CA certificate: enough to show or trust it,
// without touching the private key.
func LoadCACert(path string) (*x509.Certificate, error) {
	_, cert, _, err := readCA(path)
	return cert, err
}

// CAKeyInKeychain reports whether the CA's private key is in the Keychain
// (true) or in the file itself (false).
func CAKeyInKeychain(path string) (bool, error) {
	_, _, inFile, err := readCA(path)
	return !inFile, err
}

// LoadCA reads the CA certificate and gets its private key: from the file,
// or from the Keychain when the file holds only the certificate.
func LoadCA(path string) (tls.Certificate, error) {
	data, cert, keyInFile, err := readCA(path)
	if err != nil {
		return tls.Certificate{}, err
	}
	if keyInFile {
		pair, err := tls.X509KeyPair(data, data)
		if err != nil {
			return tls.Certificate{}, fmt.Errorf("%s: %v", path, err)
		}
		pair.Leaf = cert
		return pair, nil
	}
	key, err := KeychainKey(CAKeyTag)
	if errors.Is(err, ErrNoKeychainKey) {
		return tls.Certificate{}, fmt.Errorf("the signing key of %s is missing from the Keychain: make a new CA with `mock setup ca --new`", path)
	}
	if err != nil {
		return tls.Certificate{}, err
	}
	if pub, ok := cert.PublicKey.(*ecdsa.PublicKey); !ok || !pub.Equal(key.Public()) {
		return tls.Certificate{}, fmt.Errorf("the Keychain's signing key does not belong to %s: make a new CA with `mock setup ca --new`", path)
	}
	return tls.Certificate{Certificate: [][]byte{cert.Raw}, PrivateKey: key, Leaf: cert}, nil
}

// EnsureCA loads the CA at path, creating a new one the first time; with
// keychain, its key is made in the Keychain. generated reports whether a new
// CA was made.
func EnsureCA(path string, keychain bool) (cert tls.Certificate, generated bool, err error) {
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		if keychain {
			err = GenerateKeychainCA(path, "mockctl local CA")
		} else {
			var certPEM, keyPEM []byte
			if certPEM, keyPEM, err = GenerateCA("mockctl local CA"); err == nil {
				err = WritePrivate(path, append(certPEM, keyPEM...))
			}
		}
		if err != nil {
			return tls.Certificate{}, false, err
		}
		generated = true
	}
	cert, err = LoadCA(path)
	return cert, generated, err
}

// ImportP12 converts a PKCS#12 bundle into the PEM file mockctl signs with.
// Charles exports one via Help → SSL Proxying → Export Charles Root
// Certificate and Private Key.
func ImportP12(p12Path, password, dest string) (*x509.Certificate, error) {
	data, err := os.ReadFile(p12Path)
	if err != nil {
		return nil, err
	}
	key, cert, _, err := pkcs12.DecodeChain(data, password)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %v (wrong password?)", p12Path, err)
	}
	if !cert.IsCA {
		return nil, fmt.Errorf("certificate %q in %s is not a CA", cert.Subject.CommonName, p12Path)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	out := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw})
	out = append(out, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})...)
	if err := WritePrivate(dest, out); err != nil {
		return nil, err
	}
	return cert, nil
}

// WritePrivate writes a file only its owner can read. It writes a temporary
// file and renames it, so a reader never sees half of it.
func WritePrivate(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
