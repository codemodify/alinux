package secureboot

import (
	"bytes"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/asn1"
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func keys(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := MakeKeys(dir); err != nil {
		t.Fatal(err)
	}
	if !Exists(dir) {
		t.Fatal("no keys")
	}
	return dir
}

func TestGUID(t *testing.T) {
	text := "8be4df61-93ca-11d2-aa0d-00e098032b8c"
	g, err := ParseGUID(text)
	if err != nil || g.String() != text || g[0] != 0x61 || g[4] != 0xca || g[6] != 0xd2 || g[8] != 0xaa {
		t.Fatal(g, err)
	}
	for _, bad := range []string{"", "8be4df61", "8be4df61-93ca-11d2-aa0d-00e098032b8z"} {
		if _, err := ParseGUID(bad); err == nil {
			t.Error(bad)
		}
	}
}

func TestKeysAreKept(t *testing.T) {
	dir := keys(t)
	before, err := os.ReadFile(keyFile(dir, DB))
	if err != nil {
		t.Fatal(err)
	}
	if err = MakeKeys(dir); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(keyFile(dir, DB))
	if !bytes.Equal(before, after) {
		t.Fatal("the key was made again")
	}
	if _, err = Owner(dir); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{PK, KEK, DB} {
		k, err := Load(dir, name)
		if err != nil || k.Cert.PublicKey.(*rsa.PublicKey).N.BitLen() != 2048 {
			t.Fatal(name, err)
		}
	}
}

// verify checks a PKCS #7 signature as firmware does, and returns its content.
func verify(t *testing.T, der []byte, k Key, detached []byte) []byte {
	t.Helper()
	var outer contentInfo
	if _, err := asn1.Unmarshal(der, &outer); err != nil || !outer.ContentType.Equal(oidSignedData) {
		t.Fatal("not signed data", err)
	}
	var sd signedData
	if _, err := asn1.Unmarshal(outer.Content.Bytes, &sd); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(sd.Certificates.Bytes, k.Cert.Raw) || len(sd.SignerInfos) != 1 {
		t.Fatal("the signer's certificate is missing")
	}
	si := sd.SignerInfos[0]
	if si.IssuerAndSerial.Serial.Cmp(k.Cert.SerialNumber) != 0 {
		t.Fatal("another signer")
	}
	content := detached
	if content == nil {
		var inner asn1.RawValue
		if _, err := asn1.Unmarshal(sd.ContentInfo.Content.Bytes, &inner); err != nil {
			t.Fatal(err)
		}
		content = inner.Bytes // Authenticode: the SEQUENCE's value
	}
	signedBytes := content
	if len(si.SignedAttributes.Bytes) != 0 {
		signedBytes = append([]byte{0x31}, si.SignedAttributes.FullBytes[1:]...)
		var attributes []attribute
		if _, err := asn1.UnmarshalWithParams(signedBytes, &attributes, "set"); err != nil {
			t.Fatal(err)
		}
		digest := sha256.Sum256(content)
		found := false
		for _, a := range attributes {
			if a.Type.Equal(oidMessageDigest) {
				var got []byte
				if _, err := asn1.Unmarshal(a.Values.Bytes, &got); err != nil || !bytes.Equal(got, digest[:]) {
					t.Fatal("the message digest is wrong")
				}
				found = true
			}
		}
		if !found {
			t.Fatal("no message digest")
		}
	}
	digest := sha256.Sum256(signedBytes)
	if err := rsa.VerifyPKCS1v15(k.Cert.PublicKey.(*rsa.PublicKey), crypto.SHA256, digest[:], si.Signature); err != nil {
		t.Fatal(err)
	}
	return content
}

func TestSignPE(t *testing.T) {
	image, err := os.ReadFile("/usr/lib/systemd/boot/efi/systemd-bootx64.efi")
	if err != nil {
		t.Skip("no EFI program here to sign:", err)
	}
	dir := keys(t)
	k, err := Load(dir, DB)
	if err != nil {
		t.Fatal(err)
	}
	once, err := Sign(k, image)
	if err != nil {
		t.Fatal(err)
	}
	twice, err := Sign(k, once)
	if err != nil {
		t.Fatal(err)
	}
	if len(once) != len(twice) || len(once)%8 != 0 {
		t.Fatal("signing again does not replace the signature", len(once), len(twice))
	}
	p, err := parsePE(twice)
	if err != nil || p.certSize == 0 || p.certOffset+p.certSize != len(twice) {
		t.Fatal(p, err)
	}
	if binary.LittleEndian.Uint16(twice[p.certOffset+4:]) != 0x0200 || binary.LittleEndian.Uint16(twice[p.certOffset+6:]) != 2 {
		t.Fatal("not a WIN_CERTIFICATE of PKCS signed data")
	}
	length := int(binary.LittleEndian.Uint32(twice[p.certOffset:]))
	content := verify(t, twice[p.certOffset+8:p.certOffset+length], k, nil)
	var data asn1.RawValue
	rest, err := asn1.Unmarshal(content, &data)
	if err != nil {
		t.Fatal(err)
	}
	var info struct {
		Algorithm algorithm
		Digest    []byte
	}
	if _, err = asn1.Unmarshal(rest, &info); err != nil || !bytes.Equal(info.Digest, p.digest(twice)) {
		t.Fatal("the signed digest is not the image's", err)
	}
	// The digest leaves the signature out: signed and unsigned images agree.
	plain := append([]byte(nil), image...)
	for len(plain)%8 != 0 {
		plain = append(plain, 0)
	}
	q, _ := parsePE(plain)
	if !bytes.Equal(q.digest(plain), info.Digest) {
		t.Fatal("the digest depends on the signature")
	}
	path := filepath.Join(t.TempDir(), "x.efi")
	if err = os.WriteFile(path, image, 0o644); err != nil {
		t.Fatal(err)
	}
	if err = SignFile(k, path); err != nil {
		t.Fatal(err)
	}
	if _, err = Sign(k, []byte("MZ not a program")); err == nil {
		t.Fatal("signed what is not a PE image")
	}
}

func TestEnrollment(t *testing.T) {
	dir := keys(t)
	now := time.Date(2026, 12, 19, 3, 4, 5, 0, time.UTC)
	release := t.TempDir()
	if err := MakeReleaseKey(release, "clinux release"); err != nil {
		t.Fatal(err)
	}
	r, err := Load(release, DB)
	if err != nil || r.Cert.Subject.CommonName != "clinux release" {
		t.Fatal(err, r.Cert.Subject)
	}
	variables, err := Enrollment(dir, now, r.Cert.Raw)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(variables[0].Value, r.Cert.Raw) || bytes.Contains(variables[1].Value, r.Cert.Raw) {
		t.Fatal("the release certificate belongs in the database alone")
	}
	signers := map[string]string{DB: KEK, KEK: PK, PK: PK}
	lists := map[string]int{DB: 7, KEK: 3, PK: 1}
	for i, name := range []string{DB, KEK, PK} {
		v := variables[i]
		if v.Name != name || binary.LittleEndian.Uint32(v.Value) != 0x27 {
			t.Fatal(i, v.Name)
		}
		b := v.Value[4:]
		if !bytes.Equal(b[:16], efiTime(now)) || b[0] != 0xea || b[1] != 0x07 {
			t.Fatal("wrong time stamp", b[:16])
		}
		length := int(binary.LittleEndian.Uint32(b[16:]))
		if binary.LittleEndian.Uint16(b[22:]) != 0x0ef1 || !bytes.Equal(b[24:40], certPKCS7[:]) {
			t.Fatal("not a WIN_CERTIFICATE_UEFI_GUID")
		}
		signature, data := b[40:16+length], b[16+length:]
		count := 0
		for rest := data; len(rest) > 0; count++ {
			size := int(binary.LittleEndian.Uint32(rest[16:]))
			if !bytes.Equal(rest[:16], certX509[:]) || size > len(rest) {
				t.Fatal("bad signature list")
			}
			rest = rest[size:]
		}
		if count != lists[name] {
			t.Fatalf("%s has %d lists", name, count)
		}
		var signedPart []byte
		for _, r := range name {
			signedPart = binary.LittleEndian.AppendUint16(signedPart, uint16(r))
		}
		signedPart = append(signedPart, v.Vendor[:]...)
		signedPart = binary.LittleEndian.AppendUint32(signedPart, 0x27)
		signedPart = append(signedPart, b[:16]...)
		signedPart = append(signedPart, data...)
		k, err := Load(dir, signers[name])
		if err != nil {
			t.Fatal(err)
		}
		verify(t, signature, k, signedPart)
		openssl(t, signature, signedPart)
	}
}

// openssl checks a detached signature's form with OpenSSL, where it is installed.
func openssl(t *testing.T, signature, content []byte) {
	path, err := exec.LookPath("openssl")
	if err != nil {
		return
	}
	dir := t.TempDir()
	sig, data := filepath.Join(dir, "sig"), filepath.Join(dir, "data")
	os.WriteFile(sig, signature, 0o600)
	os.WriteFile(data, content, 0o600)
	out, err := exec.Command(path, "cms", "-verify", "-noverify", "-binary", "-inform", "DER", "-in", sig, "-content", data, "-out", os.DevNull).CombinedOutput()
	if err != nil {
		t.Fatalf("openssl: %v %s", err, out)
	}
}

// TestTrust: the release certificate is added to the database with an append write
// signed by the machine's key exchange key; one there already is left as it is.
func TestTrust(t *testing.T) {
	dir, release := keys(t), t.TempDir()
	if err := MakeReleaseKey(release, "clinux release"); err != nil {
		t.Fatal(err)
	}
	r, _ := Load(release, DB)
	now := time.Date(2026, 12, 25, 1, 2, 3, 0, time.UTC)
	v, err := TrustAppend(dir, r.Cert.Raw, now)
	if err != nil {
		t.Fatal(err)
	}
	if v.Name != DB || v.Vendor != imageSecurity || binary.LittleEndian.Uint32(v.Value) != 0x67 {
		t.Fatalf("%s %x", v.Name, v.Value[:4])
	}
	b := v.Value[4:]
	length := int(binary.LittleEndian.Uint32(b[16:]))
	signature, data := b[40:16+length], b[16+length:]
	if !bytes.Contains(data, r.Cert.Raw) || int(binary.LittleEndian.Uint32(data[16:])) != len(data) {
		t.Fatal("not one signature list of the certificate")
	}
	var signedPart []byte
	for _, c := range DB {
		signedPart = binary.LittleEndian.AppendUint16(signedPart, uint16(c))
	}
	signedPart = append(signedPart, imageSecurity[:]...)
	signedPart = binary.LittleEndian.AppendUint32(signedPart, 0x67)
	signedPart = append(signedPart, b[:16]...)
	signedPart = append(signedPart, data...)
	kek, _ := Load(dir, KEK)
	verify(t, signature, kek, signedPart)

	Efivars = t.TempDir()
	defer func() { Efivars = "/sys/firmware/efi/efivars" }()
	db := filepath.Join(Efivars, DB+"-"+imageSecurity.String())
	os.WriteFile(db, append([]byte{0x27, 0, 0, 0}, signatureList(GUID{}, kek.Cert.Raw)...), 0o644)
	if ok, err := Trusted(r.Cert.Raw); err != nil || ok {
		t.Fatal("trusted before", ok, err)
	}
	os.WriteFile(db, append([]byte{0x27, 0, 0, 0}, data...), 0o644)
	if added, err := Trust(dir, r.Cert.Raw); err != nil || added {
		t.Fatal("added one that is there", added, err)
	}
}
