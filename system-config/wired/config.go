package wired

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Folder holds one file for each card that signs in, NAME.json, root's alone; Settings
// writes them (system-config's network page).
const Folder = "/etc/system-config/wired"

// StatusFolder holds what each card's sign-in came to, NAME.json, for Settings.
const StatusFolder = "/run/system-wired-auth"

// File is what a card's file holds. Certificates are files beside it.
type File struct {
	Method     string `json:"method"`
	Identity   string `json:"identity"`
	Anonymous  string `json:"anonymous,omitempty"`
	Password   string `json:"password,omitempty"`
	CA         string `json:"ca,omitempty"`
	Domain     string `json:"domain,omitempty"`
	Cert       string `json:"cert,omitempty"`
	Key        string `json:"key,omitempty"`
	Passphrase string `json:"passphrase,omitempty"`
}

// Status is what a status file holds.
type Status struct {
	Authorized bool      `json:"authorized"`
	Text       string    `json:"text"`
	At         time.Time `json:"at"`
}

// Load reads a card's file into what Authenticate takes.
func Load(name string) (Config, error) {
	data, err := os.ReadFile(name)
	if err != nil {
		return Config{}, err
	}
	var f File
	if err := json.Unmarshal(data, &f); err != nil {
		return Config{}, fmt.Errorf("%s: %w", name, err)
	}
	c := Config{Method: f.Method, Identity: f.Identity, Anonymous: f.Anonymous, Password: f.Password, Domain: f.Domain}
	switch f.Method {
	case "tls", "peap", "ttls-pap", "ttls-mschapv2":
	default:
		return c, fmt.Errorf("%s: no sign-in %q", name, f.Method)
	}
	if f.CA != "" {
		pem, err := os.ReadFile(f.CA)
		if err != nil {
			return c, err
		}
		c.CA = x509.NewCertPool()
		if !c.CA.AppendCertsFromPEM(pem) {
			return c, fmt.Errorf("%s: no certificate in it", f.CA)
		}
	}
	if f.Method == "tls" {
		cert, err := loadPair(f.Cert, f.Key, f.Passphrase)
		if err != nil {
			return c, err
		}
		c.Certificate = &cert
	}
	return c, nil
}

func loadPair(certFile, keyFile, passphrase string) (tls.Certificate, error) {
	certPEM, err := os.ReadFile(certFile)
	if err != nil {
		return tls.Certificate{}, err
	}
	keyPEM, err := os.ReadFile(keyFile)
	if err != nil {
		return tls.Certificate{}, err
	}
	if passphrase != "" {
		block, _ := pem.Decode(keyPEM)
		if block == nil {
			return tls.Certificate{}, fmt.Errorf("%s: not a PEM file", keyFile)
		}
		//lint:ignore SA1019 the old OpenSSL form is what a password on a key file is, in the wild
		if !x509.IsEncryptedPEMBlock(block) { //nolint:staticcheck
			return tls.Certificate{}, errors.New("the key has no password, or one of a kind not read here (PKCS#8): give it without its password")
		}
		der, err := x509.DecryptPEMBlock(block, []byte(passphrase)) //nolint:staticcheck
		if err != nil {
			return tls.Certificate{}, errors.New("the key's password is wrong")
		}
		keyPEM = pem.EncodeToMemory(&pem.Block{Type: block.Type, Bytes: der})
	}
	return tls.X509KeyPair(certPEM, keyPEM)
}

// WriteStatus keeps what a card's sign-in came to.
func WriteStatus(card string, s State) error {
	if err := os.MkdirAll(StatusFolder, 0o755); err != nil {
		return err
	}
	data, _ := json.Marshal(Status{Authorized: s.Authorized, Text: s.Text, At: time.Now()})
	name := filepath.Join(StatusFolder, card+".json")
	if err := os.WriteFile(name+".new", data, 0o644); err != nil {
		return err
	}
	return os.Rename(name+".new", name)
}
