package secureboot

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"sort"
)

// pe is what Authenticode needs to know of a PE image's layout.
type pe struct {
	checksum   int // offset of the checksum
	certDir    int // offset of the certificate table's entry in the data directories
	headers    int // SizeOfHeaders
	certOffset int // the certificate table, or 0
	certSize   int
	sections   [][2]int // file offset and size of each section's data
}

func parsePE(b []byte) (pe, error) {
	var p pe
	bad := errors.New("not a PE image")
	if len(b) < 0x40 || string(b[:2]) != "MZ" {
		return p, bad
	}
	at := int(binary.LittleEndian.Uint32(b[0x3c:]))
	if at < 0 || at+24 > len(b) || string(b[at:at+4]) != "PE\x00\x00" {
		return p, bad
	}
	sections := int(binary.LittleEndian.Uint16(b[at+6:]))
	optionalSize := int(binary.LittleEndian.Uint16(b[at+20:]))
	opt := at + 24
	if opt+optionalSize > len(b) || optionalSize < 96 {
		return p, bad
	}
	directories := 0
	switch binary.LittleEndian.Uint16(b[opt:]) {
	case 0x10b: // PE32
		directories = opt + 96
	case 0x20b: // PE32+
		directories = opt + 112
	default:
		return p, bad
	}
	count := int(binary.LittleEndian.Uint32(b[directories-4:]))
	if count < 5 || directories+5*8 > opt+optionalSize {
		return p, errors.New("the PE image has no certificate table entry")
	}
	p.checksum = opt + 64
	p.certDir = directories + 4*8
	p.headers = int(binary.LittleEndian.Uint32(b[opt+60:]))
	p.certOffset = int(binary.LittleEndian.Uint32(b[p.certDir:]))
	p.certSize = int(binary.LittleEndian.Uint32(b[p.certDir+4:]))
	if p.headers > len(b) || p.certDir+8 > p.headers {
		return p, bad
	}
	if p.certSize != 0 && (p.certOffset+p.certSize != len(b) || p.certOffset < p.headers) {
		return p, errors.New("the PE image's certificates are not at its end")
	}
	table := opt + optionalSize
	if table+sections*40 > len(b) {
		return p, bad
	}
	for i := range sections {
		s := table + i*40
		size, offset := int(binary.LittleEndian.Uint32(b[s+16:])), int(binary.LittleEndian.Uint32(b[s+20:]))
		if size == 0 {
			continue
		}
		if offset < 0 || offset+size > len(b) {
			return p, fmt.Errorf("section %d is outside the image", i)
		}
		p.sections = append(p.sections, [2]int{offset, size})
	}
	sort.Slice(p.sections, func(i, j int) bool { return p.sections[i][0] < p.sections[j][0] })
	return p, nil
}

// digest is the image's Authenticode SHA-256, computed as EDK2's firmware does:
// the headers without the checksum and the certificate entry, each section's data
// in file order, then what follows them up to the certificates.
func (p pe) digest(b []byte) []byte {
	h := sha256.New()
	h.Write(b[:p.checksum])
	h.Write(b[p.checksum+4 : p.certDir])
	h.Write(b[p.certDir+8 : p.headers])
	hashed := p.headers
	for _, s := range p.sections {
		h.Write(b[s[0] : s[0]+s[1]])
		hashed += s[1]
	}
	end := len(b) - p.certSize
	if end > hashed {
		h.Write(b[hashed:end])
	}
	return h.Sum(nil)
}

// SignFile signs the PE image at path with k, in place. A signature it had is
// replaced.
func SignFile(k Key, path string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	signedImage, err := Sign(k, b)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	return writeFile(path, signedImage, info.Mode().Perm())
}

// Sign returns the PE image b signed with k.
func Sign(k Key, b []byte) ([]byte, error) {
	p, err := parsePE(b)
	if err != nil {
		return nil, err
	}
	// Without its old certificates, and padded to eight bytes, where the new
	// table starts; the padding is part of what is signed.
	image := append([]byte(nil), b[:len(b)-p.certSize]...)
	binary.LittleEndian.PutUint64(image[p.certDir:], 0)
	p.certSize, p.certOffset = 0, 0
	for len(image)%8 != 0 {
		image = append(image, 0)
	}
	value, err := indirectData(p.digest(image))
	if err != nil {
		return nil, err
	}
	signature, err := signed(k, oidIndirectData, value, true, false)
	if err != nil {
		return nil, err
	}
	// WIN_CERTIFICATE: length, revision 2.0, PKCS signed data.
	entry := binary.LittleEndian.AppendUint32(nil, uint32(8+len(signature)))
	entry = binary.LittleEndian.AppendUint16(entry, 0x0200)
	entry = binary.LittleEndian.AppendUint16(entry, 0x0002)
	entry = append(entry, signature...)
	for len(entry)%8 != 0 {
		entry = append(entry, 0)
	}
	binary.LittleEndian.PutUint32(image[p.certDir:], uint32(len(image)))
	binary.LittleEndian.PutUint32(image[p.certDir+4:], uint32(len(entry)))
	return append(image, entry...), nil
}
