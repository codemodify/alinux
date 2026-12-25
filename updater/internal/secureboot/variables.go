package secureboot

import (
	"bytes"
	"embed"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"
)

// GUID is a UEFI GUID as firmware stores it: the first three fields little endian.
type GUID [16]byte

// ParseGUID reads a GUID written as text.
func ParseGUID(text string) (GUID, error) {
	var g GUID
	b, err := hex.DecodeString(strings.ReplaceAll(text, "-", ""))
	if err != nil || len(b) != 16 || len(text) != 36 {
		return g, fmt.Errorf("%q is not a GUID", text)
	}
	copy(g[:], b)
	g[0], g[1], g[2], g[3] = b[3], b[2], b[1], b[0]
	g[4], g[5], g[6], g[7] = b[5], b[4], b[7], b[6]
	return g, nil
}

func mustGUID(text string) GUID {
	g, err := ParseGUID(text)
	if err != nil {
		panic(err)
	}
	return g
}

var (
	globalVariable   = mustGUID("8be4df61-93ca-11d2-aa0d-00e098032b8c")
	imageSecurity    = mustGUID("d719b2cb-3d3a-4596-a3bc-dad00e67656f")
	certX509         = mustGUID("a5c059a1-94e4-4aa7-87b5-ab155c2bf072")
	certPKCS7        = mustGUID("4aafd29d-68df-49ee-8aa9-347d375665a7")
	microsoftOwner   = mustGUID("77fa9abd-0359-4d32-bd60-28f4e78f784b")
	timeBasedWritten = uint32(0x01 | 0x02 | 0x04 | 0x20) // non-volatile, boot and run time, time-based authenticated
	appendWrite      = uint32(0x40)                      // added to what the variable holds
)

// Microsoft's certificates, from github.com/microsoft/secureboot_objects: the graphics
// cards and other devices of most machines carry firmware Microsoft signed, which
// does not start without them.
//
//go:embed microsoft/*.der
var microsoft embed.FS

func microsoftCerts(prefix string) ([][]byte, error) {
	entries, err := microsoft.ReadDir("microsoft")
	if err != nil {
		return nil, err
	}
	var out [][]byte
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), prefix) {
			b, err := microsoft.ReadFile("microsoft/" + e.Name())
			if err != nil {
				return nil, err
			}
			out = append(out, b)
		}
	}
	return out, nil
}

// signatureList is an EFI_SIGNATURE_LIST holding one X.509 certificate.
func signatureList(owner GUID, der []byte) []byte {
	size := 16 + len(der)
	b := append([]byte(nil), certX509[:]...)
	b = binary.LittleEndian.AppendUint32(b, uint32(28+size))
	b = binary.LittleEndian.AppendUint32(b, 0)
	b = binary.LittleEndian.AppendUint32(b, uint32(size))
	b = append(b, owner[:]...)
	return append(b, der...)
}

// efiTime is an EFI_TIME as time-based authentication wants it: the fields after the
// seconds are zero.
func efiTime(t time.Time) []byte {
	t = t.UTC()
	b := binary.LittleEndian.AppendUint16(nil, uint16(t.Year()))
	b = append(b, byte(t.Month()), byte(t.Day()), byte(t.Hour()), byte(t.Minute()), byte(t.Second()))
	return append(b, make([]byte, 9)...)
}

// authenticated is a variable's new value signed by k as firmware takes it: an
// EFI_VARIABLE_AUTHENTICATION_2 and then the data.
func authenticated(k Key, name string, vendor GUID, attributes uint32, data []byte, now time.Time) ([]byte, error) {
	stamp := efiTime(now)
	var signedPart []byte
	for _, u := range utf16.Encode([]rune(name)) {
		signedPart = binary.LittleEndian.AppendUint16(signedPart, u)
	}
	signedPart = append(signedPart, vendor[:]...)
	signedPart = binary.LittleEndian.AppendUint32(signedPart, attributes)
	signedPart = append(signedPart, stamp...)
	signedPart = append(signedPart, data...)
	signature, err := signed(k, oidData, signedPart, false, true)
	if err != nil {
		return nil, err
	}
	b := append([]byte(nil), stamp...)
	b = binary.LittleEndian.AppendUint32(b, uint32(24+len(signature)))
	b = binary.LittleEndian.AppendUint16(b, 0x0200)
	b = binary.LittleEndian.AppendUint16(b, 0x0ef1)
	b = append(b, certPKCS7[:]...)
	b = append(b, signature...)
	return append(b, data...), nil
}

// Variables are the firmware variables enrolling sets, in the order they are
// written: db and KEK while the firmware is still in setup mode, PK last, which
// ends it.
type Variable struct {
	Name   string
	Vendor GUID
	Value  []byte // what is written to efivarfs: attributes, authentication, data
}

// Enrollment is what enrolling the keys in dir writes, with Microsoft's beside them,
// and the release certificates (DER) in the database too.
func Enrollment(dir string, now time.Time, release ...[]byte) ([]Variable, error) {
	owner, err := Owner(dir)
	if err != nil {
		return nil, err
	}
	keys := map[string]Key{}
	for _, name := range []string{PK, KEK, DB} {
		if keys[name], err = Load(dir, name); err != nil {
			return nil, err
		}
	}
	var out []Variable
	for _, v := range []struct {
		name, prefix, signer string
		vendor               GUID
	}{{DB, "db-", KEK, imageSecurity}, {KEK, "kek-", PK, globalVariable}, {PK, "", PK, globalVariable}} {
		data := signatureList(owner, keys[v.name].Cert.Raw)
		if v.name == DB {
			for _, c := range release {
				data = append(data, signatureList(owner, c)...)
			}
		}
		if v.prefix != "" {
			certs, err := microsoftCerts(v.prefix)
			if err != nil {
				return nil, err
			}
			for _, c := range certs {
				data = append(data, signatureList(microsoftOwner, c)...)
			}
		}
		value, err := authenticated(keys[v.signer], v.name, v.vendor, timeBasedWritten, data, now)
		if err != nil {
			return nil, err
		}
		out = append(out, Variable{Name: v.name, Vendor: v.vendor,
			Value: append(binary.LittleEndian.AppendUint32(nil, timeBasedWritten), value...)})
	}
	return out, nil
}

// Efivars is where Linux shows the firmware's variables (a variable for tests).
var Efivars = "/sys/firmware/efi/efivars"

func (g GUID) String() string {
	b := g
	b[0], b[1], b[2], b[3] = g[3], g[2], g[1], g[0]
	b[4], b[5], b[6], b[7] = g[5], g[4], g[7], g[6]
	h := hex.EncodeToString(b[:])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

// Enroll gives firmware in setup mode the keys in dir, with Microsoft's, and the
// release certificates (DER) in the database.
func Enroll(dir string, release ...[]byte) error {
	variables, err := Enrollment(dir, time.Now(), release...)
	if err != nil {
		return err
	}
	for _, v := range variables {
		if err = writeVariable(filepath.Join(Efivars, v.Name+"-"+v.Vendor.String()), v.Value); err != nil {
			return fmt.Errorf("the firmware did not take %s: %w", v.Name, err)
		}
	}
	return nil
}

// Trusted says whether the firmware's database holds the certificate (DER).
func Trusted(der []byte) (bool, error) {
	db, err := os.ReadFile(filepath.Join(Efivars, DB+"-"+imageSecurity.String()))
	if err != nil {
		return false, err
	}
	return bytes.Contains(db, der), nil
}

// TrustAppend is what Trust writes: the certificate added to the database, signed
// with the key exchange key in dir.
func TrustAppend(dir string, der []byte, now time.Time) (Variable, error) {
	owner, err := Owner(dir)
	if err != nil {
		return Variable{}, err
	}
	kek, err := Load(dir, KEK)
	if err != nil {
		return Variable{}, err
	}
	attributes := timeBasedWritten | appendWrite
	value, err := authenticated(kek, DB, imageSecurity, attributes, signatureList(owner, der), now)
	if err != nil {
		return Variable{}, err
	}
	return Variable{Name: DB, Vendor: imageSecurity, Value: append(binary.LittleEndian.AppendUint32(nil, attributes), value...)}, nil
}

// Trust adds the certificate (DER) to the database of firmware that has the keys
// in dir, so that what it signed starts too: a distribution's installer image.
// It says whether it added it; a certificate there already is left.
func Trust(dir string, der []byte) (bool, error) {
	if ok, err := Trusted(der); err != nil || ok {
		return false, err
	}
	v, err := TrustAppend(dir, der, time.Now())
	if err != nil {
		return false, err
	}
	if err = writeVariable(filepath.Join(Efivars, v.Name+"-"+v.Vendor.String()), v.Value); err != nil {
		return false, fmt.Errorf("the firmware did not take the certificate: %w", err)
	}
	return Trusted(der)
}

// writeVariable writes a variable in one write, as efivarfs wants, after lifting
// the flag that keeps a variable that is there from being changed by accident.
func writeVariable(path string, value []byte) error {
	if f, err := os.Open(path); err == nil {
		const getFlags, setFlags, immutable = 0x80086601, 0x40086602, 0x10
		var flags int32
		_, _, e := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), getFlags, uintptr(unsafe.Pointer(&flags)))
		if e == 0 && flags&immutable != 0 {
			flags &^= immutable
			_, _, e = syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), setFlags, uintptr(unsafe.Pointer(&flags)))
		}
		f.Close()
		if e != 0 {
			return e
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	fd, err := syscall.Open(path, syscall.O_WRONLY|syscall.O_CREAT, 0o644)
	if err != nil {
		return err
	}
	defer syscall.Close(fd)
	n, err := syscall.Write(fd, value)
	if err == nil && n != len(value) {
		err = errors.New("written in part")
	}
	return err
}
