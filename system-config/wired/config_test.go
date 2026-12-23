package wired

import (
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"
)

// A card's file: a password sign-in with the company's CA, and a certificate one.
func TestLoad(t *testing.T) {
	k := makePKI(t)
	dir := t.TempDir()
	write := func(name, text string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	ca := write("ca.pem", string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: k.user.Certificate[1]})))
	cert := write("me.pem", string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: k.user.Certificate[0]})))
	der, _ := x509.MarshalPKCS8PrivateKey(k.user.PrivateKey)
	key := write("me.key", string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})))

	c, err := Load(write("eth0.json", `{"method":"peap","identity":"ann","password":"pw","ca":"`+ca+`","domain":"radius.example.com"}`))
	if err != nil || c.CA == nil || c.Password != "pw" || c.Certificate != nil {
		t.Fatal(c, err)
	}
	c, err = Load(write("eth1.json", `{"method":"tls","identity":"laptop","cert":"`+cert+`","key":"`+key+`"}`))
	if err != nil || c.Certificate == nil {
		t.Fatal(err)
	}
	if _, err := Load(write("eth2.json", `{"method":"md5","identity":"x"}`)); err == nil {
		t.Error("a sign-in not spoken")
	}
	if _, err := Load(write("eth3.json", `{"method":"tls","identity":"x","cert":"`+cert+`","key":"`+key+`","passphrase":"pw"}`)); err == nil {
		t.Error("a password for a key that has none")
	}
}
