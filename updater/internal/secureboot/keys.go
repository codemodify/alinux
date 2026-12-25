// Package secureboot makes a machine's own Secure Boot keys, signs EFI programs
// with them, and enrolls them in firmware that is in setup mode. It does what
// sbctl did for system-update, with Go's standard library only, and reads the
// keys sbctl made before it: keys/{PK,KEK,db}/NAME.{key,pem} and GUID.
package secureboot

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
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
)

// Key is a signing key and its certificate.
type Key struct {
	Signer crypto.Signer
	Cert   *x509.Certificate
}

// Names of the three keys, from the top: the platform key, the key exchange key
// and the database key that signs what starts.
const (
	PK  = "PK"
	KEK = "KEK"
	DB  = "db"
)

func keyFile(dir, name string) string  { return filepath.Join(dir, "keys", name, name+".key") }
func certFile(dir, name string) string { return filepath.Join(dir, "keys", name, name+".pem") }

// Exists says whether dir holds the database key, the one that signs.
func Exists(dir string) bool {
	_, err := os.Stat(keyFile(dir, DB))
	return err == nil
}

// MakeKeys makes the three keys and the owner's GUID in dir. Keys that are there
// are kept.
func MakeKeys(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(dir, "GUID")); errors.Is(err, os.ErrNotExist) {
		g := make([]byte, 16)
		if _, err := rand.Read(g); err != nil {
			return err
		}
		g[6], g[8] = g[6]&0x0f|0x40, g[8]&0x3f|0x80 // a random UUID
		text := fmt.Sprintf("%x-%x-%x-%x-%x", g[0:4], g[4:6], g[6:8], g[8:10], g[10:16])
		if err := writeFile(filepath.Join(dir, "GUID"), []byte(text), 0o600); err != nil {
			return err
		}
	}
	for _, name := range []string{PK, KEK, DB} {
		if err := makeKey(dir, name, name+" of this machine"); err != nil {
			return err
		}
	}
	return nil
}

// MakeReleaseKey makes a distribution's release key in dir, unless it is there: a
// database key alone, named commonName, that signs the installer image. Machines
// add its certificate to their firmware's database beside their own (Trust), so
// that its signed images start on them.
func MakeReleaseKey(dir, commonName string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return makeKey(dir, DB, commonName)
}

// Certificate is the certificate of one of the keys in dir, in PEM.
func Certificate(dir, name string) ([]byte, error) { return os.ReadFile(certFile(dir, name)) }

// makeKey makes one key and its certificate in dir, unless the key is there.
func makeKey(dir, name, commonName string) error {
	if _, err := os.Stat(keyFile(dir, name)); err == nil {
		return nil
	}
	// RSA 2048: the size that all firmware verifies.
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return err
	}
	subject := pkix.Name{CommonName: commonName}
	id := sha256.Sum256(x509.MarshalPKCS1PublicKey(&key.PublicKey))
	template := &x509.Certificate{SerialNumber: serial, Subject: subject, Issuer: subject,
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().AddDate(30, 0, 0),
		SubjectKeyId: id[:20], KeyUsage: x509.KeyUsageDigitalSignature, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(keyFile(dir, name)), 0o700); err != nil {
		return err
	}
	private, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return err
	}
	if err = writeFile(certFile(dir, name), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		return err
	}
	// The key last: it says the pair is whole.
	if err = writeFile(keyFile(dir, name), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: private}), 0o600); err != nil {
		return err
	}
	return nil
}

// Load reads one of the keys in dir.
func Load(dir, name string) (Key, error) {
	var k Key
	b, err := os.ReadFile(certFile(dir, name))
	if err != nil {
		return k, err
	}
	block, _ := pem.Decode(b)
	if block == nil {
		return k, fmt.Errorf("%s: not a certificate", certFile(dir, name))
	}
	if k.Cert, err = x509.ParseCertificate(block.Bytes); err != nil {
		return k, err
	}
	if b, err = os.ReadFile(keyFile(dir, name)); err != nil {
		return k, err
	}
	if block, _ = pem.Decode(b); block == nil {
		return k, fmt.Errorf("%s: not a key", keyFile(dir, name))
	}
	var parsed any
	switch block.Type {
	case "RSA PRIVATE KEY":
		parsed, err = x509.ParsePKCS1PrivateKey(block.Bytes)
	default:
		parsed, err = x509.ParsePKCS8PrivateKey(block.Bytes)
	}
	if err != nil {
		return k, err
	}
	signer, ok := parsed.(*rsa.PrivateKey)
	if !ok {
		return k, fmt.Errorf("%s: only RSA keys sign for firmware", keyFile(dir, name))
	}
	k.Signer = signer
	return k, nil
}

// Owner is the GUID that marks the machine's own entries in the firmware's lists.
func Owner(dir string) (GUID, error) {
	b, err := os.ReadFile(filepath.Join(dir, "GUID"))
	if err != nil {
		return GUID{}, err
	}
	return ParseGUID(strings.TrimSpace(string(b)))
}

// writeFile writes a whole file and makes it last before it takes the name.
func writeFile(name string, data []byte, mode os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(name), ".new-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Chmod(mode)
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), name)
}
