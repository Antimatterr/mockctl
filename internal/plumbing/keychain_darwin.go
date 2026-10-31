//go:build darwin

package plumbing

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"errors"
	"fmt"
	"io"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
)

// A Keychain key is made inside the login keychain and marked non-extractable:
// its private half never leaves it, so no program can copy it. Using it is
// limited by the keychain's access list: the program that made it (mock)
// signs freely; any other program makes macOS ask the user first. Calls go
// to CoreFoundation and Security.framework through purego (no cgo).

// ErrNoKeychainKey means the Keychain holds no key with that tag.
var ErrNoKeychainKey = errors.New("no such key in the Keychain")

const (
	cfStringEncodingUTF8 = 0x08000100
	cfNumberSInt32Type   = 3
	errSecItemNotFound   = -25300
)

var cf struct {
	once sync.Once
	err  error

	release           func(ref uintptr)
	dictCreateMutable func(alloc uintptr, capacity int, keyCallbacks, valueCallbacks uintptr) uintptr
	dictSetValue      func(dict, key, value uintptr)
	stringCreate      func(alloc uintptr, s *byte, encoding uint32) uintptr
	stringGetCString  func(s uintptr, buf *byte, size int, encoding uint32) bool
	dataCreate        func(alloc uintptr, bytes *byte, length int) uintptr
	dataGetLength     func(data uintptr) int
	dataGetBytePtr    func(data uintptr) uintptr
	numberCreate      func(alloc uintptr, typ int, value unsafe.Pointer) uintptr
	errorCopyDesc     func(err uintptr) uintptr

	keyCreateRandom      func(params uintptr, err *uintptr) uintptr
	keyCopyPublic        func(key uintptr) uintptr
	keyCopyExternalBytes func(key uintptr, err *uintptr) uintptr
	keyCreateSignature   func(key, algorithm, data uintptr, err *uintptr) uintptr
	itemCopyMatching     func(query uintptr, result *uintptr) int32
	itemDelete           func(query uintptr) int32

	// Constants exported by the frameworks.
	boolTrue, boolFalse    uintptr
	dictKeyCB, dictValueCB uintptr // addresses of the callback structs
	secClass, secClassKey, keyType, keyTypeEC, keySizeInBits, isPermanent, isExtractable,
	label, applicationTag, privateKeyAttrs, keyClass, keyClassPrivate, returnRef, algECDSASHA256 uintptr
}

func loadKeychain() error {
	cf.once.Do(func() { cf.err = loadKeychainFuncs() })
	return cf.err
}

func loadKeychainFuncs() error {
	core, err := purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		return fmt.Errorf("loading CoreFoundation: %v", err)
	}
	sec, err := purego.Dlopen("/System/Library/Frameworks/Security.framework/Security", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		return fmt.Errorf("loading Security: %v", err)
	}
	for _, f := range []struct {
		lib  uintptr
		fn   any
		name string
	}{
		{core, &cf.release, "CFRelease"},
		{core, &cf.dictCreateMutable, "CFDictionaryCreateMutable"},
		{core, &cf.dictSetValue, "CFDictionarySetValue"},
		{core, &cf.stringCreate, "CFStringCreateWithCString"},
		{core, &cf.stringGetCString, "CFStringGetCString"},
		{core, &cf.dataCreate, "CFDataCreate"},
		{core, &cf.dataGetLength, "CFDataGetLength"},
		{core, &cf.dataGetBytePtr, "CFDataGetBytePtr"},
		{core, &cf.numberCreate, "CFNumberCreate"},
		{core, &cf.errorCopyDesc, "CFErrorCopyDescription"},
		{sec, &cf.keyCreateRandom, "SecKeyCreateRandomKey"},
		{sec, &cf.keyCopyPublic, "SecKeyCopyPublicKey"},
		{sec, &cf.keyCopyExternalBytes, "SecKeyCopyExternalRepresentation"},
		{sec, &cf.keyCreateSignature, "SecKeyCreateSignature"},
		{sec, &cf.itemCopyMatching, "SecItemCopyMatching"},
		{sec, &cf.itemDelete, "SecItemDelete"},
	} {
		purego.RegisterLibFunc(f.fn, f.lib, f.name)
	}
	// Addresses of exported structs, and values of exported CFTypeRef variables.
	for _, a := range []struct {
		lib  uintptr
		dst  *uintptr
		name string
	}{{core, &cf.dictKeyCB, "kCFTypeDictionaryKeyCallBacks"}, {core, &cf.dictValueCB, "kCFTypeDictionaryValueCallBacks"}} {
		addr, err := purego.Dlsym(a.lib, a.name)
		if err != nil {
			return err
		}
		*a.dst = addr
	}
	for _, g := range []struct {
		lib  uintptr
		dst  *uintptr
		name string
	}{
		{core, &cf.boolTrue, "kCFBooleanTrue"},
		{core, &cf.boolFalse, "kCFBooleanFalse"},
		{sec, &cf.secClass, "kSecClass"},
		{sec, &cf.secClassKey, "kSecClassKey"},
		{sec, &cf.keyType, "kSecAttrKeyType"},
		{sec, &cf.keyTypeEC, "kSecAttrKeyTypeECSECPrimeRandom"},
		{sec, &cf.keySizeInBits, "kSecAttrKeySizeInBits"},
		{sec, &cf.isPermanent, "kSecAttrIsPermanent"},
		{sec, &cf.isExtractable, "kSecAttrIsExtractable"},
		{sec, &cf.label, "kSecAttrLabel"},
		{sec, &cf.applicationTag, "kSecAttrApplicationTag"},
		{sec, &cf.privateKeyAttrs, "kSecPrivateKeyAttrs"},
		{sec, &cf.keyClass, "kSecAttrKeyClass"},
		{sec, &cf.keyClassPrivate, "kSecAttrKeyClassPrivate"},
		{sec, &cf.returnRef, "kSecReturnRef"},
		{sec, &cf.algECDSASHA256, "kSecKeyAlgorithmECDSASignatureDigestX962SHA256"},
	} {
		addr, err := purego.Dlsym(g.lib, g.name)
		if err != nil {
			return err
		}
		*g.dst = **(**uintptr)(unsafe.Pointer(&addr)) // the variable's value
	}
	return nil
}

// cfObjects releases the CoreFoundation objects made for one call.
type cfObjects []uintptr

func (o *cfObjects) add(ref uintptr) uintptr { *o = append(*o, ref); return ref }

func (o *cfObjects) free() {
	for _, ref := range *o {
		if ref != 0 {
			cf.release(ref)
		}
	}
}

func (o *cfObjects) data(b []byte) uintptr {
	if len(b) == 0 {
		return o.add(cf.dataCreate(0, nil, 0))
	}
	return o.add(cf.dataCreate(0, &b[0], len(b)))
}

func (o *cfObjects) str(s string) uintptr {
	b := append([]byte(s), 0)
	return o.add(cf.stringCreate(0, &b[0], cfStringEncodingUTF8))
}

func (o *cfObjects) dict(pairs ...uintptr) uintptr {
	d := o.add(cf.dictCreateMutable(0, 0, cf.dictKeyCB, cf.dictValueCB))
	for i := 0; i+1 < len(pairs); i += 2 {
		cf.dictSetValue(d, pairs[i], pairs[i+1])
	}
	return d
}

func cfBytes(data uintptr) []byte {
	n := cf.dataGetLength(data)
	p := cf.dataGetBytePtr(data)
	if n == 0 || p == 0 {
		return nil
	}
	return append([]byte(nil), unsafe.Slice(*(**byte)(unsafe.Pointer(&p)), n)...)
}

func cfErrorText(err uintptr) string {
	if err == 0 {
		return "unknown error"
	}
	defer cf.release(err)
	desc := cf.errorCopyDesc(err)
	if desc == 0 {
		return "unknown error"
	}
	defer cf.release(desc)
	buf := make([]byte, 1024)
	if !cf.stringGetCString(desc, &buf[0], len(buf), cfStringEncodingUTF8) {
		return "unknown error"
	}
	for i, c := range buf {
		if c == 0 {
			return string(buf[:i])
		}
	}
	return string(buf)
}

// KeychainSigner signs with a private key held in the Keychain.
type KeychainSigner struct {
	ref uintptr // SecKeyRef of the private key, kept for the process's life
	pub *ecdsa.PublicKey
}

// NewKeychainKey makes a new P-256 private key inside the login keychain,
// marked non-extractable, replacing any key with the same tag.
func NewKeychainKey(tag, label string) (*KeychainSigner, error) {
	if err := loadKeychain(); err != nil {
		return nil, err
	}
	if err := DeleteKeychainKey(tag); err != nil {
		return nil, err
	}
	var o cfObjects
	defer o.free()
	bits := int32(256)
	params := o.dict(
		cf.keyType, cf.keyTypeEC,
		cf.keySizeInBits, o.add(cf.numberCreate(0, cfNumberSInt32Type, unsafe.Pointer(&bits))),
		cf.privateKeyAttrs, o.dict(
			cf.isPermanent, cf.boolTrue,
			cf.isExtractable, cf.boolFalse,
			cf.applicationTag, o.data([]byte(tag)),
			cf.label, o.str(label),
		),
	)
	var cfErr uintptr
	key := cf.keyCreateRandom(params, &cfErr)
	if key == 0 {
		return nil, fmt.Errorf("making a key in the Keychain: %s", cfErrorText(cfErr))
	}
	return newKeychainSigner(key)
}

// KeychainKey finds the private key with this tag.
func KeychainKey(tag string) (*KeychainSigner, error) {
	if err := loadKeychain(); err != nil {
		return nil, err
	}
	var o cfObjects
	defer o.free()
	query := o.dict(
		cf.secClass, cf.secClassKey,
		cf.applicationTag, o.data([]byte(tag)),
		cf.keyClass, cf.keyClassPrivate,
		cf.returnRef, cf.boolTrue,
	)
	var ref uintptr
	switch st := cf.itemCopyMatching(query, &ref); st {
	case 0:
		return newKeychainSigner(ref)
	case errSecItemNotFound:
		return nil, ErrNoKeychainKey
	default:
		return nil, fmt.Errorf("finding the key in the Keychain: OSStatus %d", st)
	}
}

// DeleteKeychainKey removes every key with this tag; none is fine.
func DeleteKeychainKey(tag string) error {
	if err := loadKeychain(); err != nil {
		return err
	}
	for i := 0; i < 10; i++ {
		var o cfObjects
		st := cf.itemDelete(o.dict(cf.secClass, cf.secClassKey, cf.applicationTag, o.data([]byte(tag))))
		o.free()
		switch st {
		case 0:
			continue // there may be more
		case errSecItemNotFound:
			return nil
		default:
			return fmt.Errorf("removing the key from the Keychain: OSStatus %d", st)
		}
	}
	return nil
}

func newKeychainSigner(priv uintptr) (*KeychainSigner, error) {
	pubRef := cf.keyCopyPublic(priv)
	if pubRef == 0 {
		cf.release(priv)
		return nil, errors.New("the Keychain key has no public half")
	}
	defer cf.release(pubRef)
	var cfErr uintptr
	data := cf.keyCopyExternalBytes(pubRef, &cfErr)
	if data == 0 {
		cf.release(priv)
		return nil, fmt.Errorf("reading the Keychain key's public half: %s", cfErrorText(cfErr))
	}
	defer cf.release(data)
	pub, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), cfBytes(data))
	if err != nil {
		cf.release(priv)
		return nil, err
	}
	return &KeychainSigner{ref: priv, pub: pub}, nil
}

func (k *KeychainSigner) Public() crypto.PublicKey { return k.pub }

// Sign signs a SHA-256 digest; the signature is ASN.1 DER, as crypto/x509 expects.
func (k *KeychainSigner) Sign(_ io.Reader, digest []byte, opts crypto.SignerOpts) ([]byte, error) {
	if opts.HashFunc() != crypto.SHA256 {
		return nil, fmt.Errorf("the Keychain key signs SHA-256 digests only, not %v", opts.HashFunc())
	}
	var o cfObjects
	defer o.free()
	var cfErr uintptr
	sig := cf.keyCreateSignature(k.ref, cf.algECDSASHA256, o.data(digest), &cfErr)
	if sig == 0 {
		return nil, fmt.Errorf("signing with the Keychain key: %s", cfErrorText(cfErr))
	}
	defer cf.release(sig)
	return cfBytes(sig), nil
}

// Extractable reports whether the private key's bytes can be read out; it
// must be false.
func (k *KeychainSigner) Extractable() bool {
	var cfErr uintptr
	data := cf.keyCopyExternalBytes(k.ref, &cfErr)
	if data == 0 {
		if cfErr != 0 {
			cf.release(cfErr)
		}
		return false
	}
	cf.release(data)
	return true
}
