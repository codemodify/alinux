package wired

import (
	"bytes"
	"crypto/subtle"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"strings"
)

// PEAPv0 (Microsoft's): inside the tunnel, EAP without its header (code, number,
// length), but for the Extensions, which come whole. The password goes as MSCHAPv2.
func peap(conn *tls.Conn, cfg Config) error {
	buf := make([]byte, 16384)
	var expect string // the server's proof, after our MSCHAPv2 answer
	refused := false  // the server said the password is wrong
	for {
		n, err := conn.Read(buf)
		if err != nil {
			return err
		}
		p := buf[:n]
		if len(p) >= 5 && (p[0] == codeRequest || p[0] == codeResponse) && int(binary.BigEndian.Uint16(p[2:4])) == len(p) && p[4] == typeExtensions {
			ok, err := result(p[5:])
			if err != nil {
				return err
			}
			value := byte(1)
			if !ok || expect != "" || refused {
				value = 2 // a failure, or MSCHAPv2 did not end well
			}
			tlv := []byte{0x80, 0x03, 0, 2, 0, value}
			if _, err := conn.Write(eapPacket(codeResponse, p[1], append([]byte{typeExtensions}, tlv...))); err != nil {
				return err
			}
			if value != 1 {
				if refused {
					return errors.New("the user name or the password is wrong")
				}
				return errFailed
			}
			continue
		}
		if len(p) == 0 {
			continue
		}
		var answer []byte
		switch p[0] {
		case typeIdentity:
			answer = append([]byte{typeIdentity}, cfg.Identity...)
		case typeNotification:
			answer = []byte{typeNotification}
		case typeMSCHAPv2:
			if len(p) >= 2 && p[1] == 4 { // failure: say so, and the server ends it
				refused, answer = true, []byte{typeMSCHAPv2, 4}
				break
			}
			if answer, expect, err = mschapv2(p, cfg, expect); err != nil {
				return err
			}
		default:
			answer = []byte{typeNak, typeMSCHAPv2}
		}
		if _, err := conn.Write(answer); err != nil {
			return err
		}
	}
}

// result reads the Result TLV of the Extensions: true for success.
func result(tlvs []byte) (bool, error) {
	for len(tlvs) >= 4 {
		kind := binary.BigEndian.Uint16(tlvs) & 0x3fff
		n := int(binary.BigEndian.Uint16(tlvs[2:]))
		if 4+n > len(tlvs) {
			break
		}
		if kind == 3 && n == 2 {
			return binary.BigEndian.Uint16(tlvs[4:]) == 1, nil
		}
		tlvs = tlvs[4+n:]
	}
	return false, errors.New("the server's result is missing")
}

// mschapv2 answers one MSCHAPv2 message (from its type on): a challenge, the server's
// success with its proof, or its failure.
func mschapv2(p []byte, cfg Config, expect string) (answer []byte, next string, err error) {
	if len(p) < 5 {
		return nil, "", errors.New("a broken MSCHAPv2 message")
	}
	op, id := p[1], p[2]
	switch op {
	case 1: // challenge
		if len(p) < 22 || p[5] != 16 {
			return nil, "", errors.New("a broken MSCHAPv2 challenge")
		}
		auth := p[6:22]
		peer := random(16)
		nt := ntResponse(auth, peer, cfg.Identity, cfg.Password)
		value := append(append(append(append([]byte{}, peer...), make([]byte, 8)...), nt...), 0)
		body := append(append([]byte{49}, value...), cfg.Identity...)
		msg := []byte{typeMSCHAPv2, 2, id, 0, 0}
		binary.BigEndian.PutUint16(msg[3:], uint16(4+len(body)))
		return append(msg, body...), authenticatorResponse(auth, peer, nt, cfg.Identity, cfg.Password), nil
	case 3: // success, with the server's proof
		said := string(p[5:])
		proof, _, _ := strings.Cut(said, " ")
		if expect == "" || subtle.ConstantTimeCompare([]byte(proof), []byte(expect)) != 1 {
			return nil, "", errors.New("the server could not prove it knows the password: it may not be the company's")
		}
		return []byte{typeMSCHAPv2, 3}, "", nil
	case 4: // failure
		return nil, "", errors.New("the user name or the password is wrong")
	}
	return nil, "", errors.New("an MSCHAPv2 message not known")
}

// AVPs of TTLS (RFC 5281, Diameter's form), and Microsoft's MSCHAPv2 ones.
const (
	avpUserName     = 1
	avpUserPassword = 2
	avpMandatory    = 0x40
	avpVendor       = 0x80
	vendorMicrosoft = 311
	avpChallenge    = 11
	avpResponse     = 25
	avpSuccess      = 26
)

func avp(code uint32, vendor uint32, data []byte) []byte {
	flags := byte(avpMandatory)
	head := 8
	if vendor != 0 {
		flags |= avpVendor
		head = 12
	}
	out := make([]byte, head, head+len(data)+3)
	binary.BigEndian.PutUint32(out, code)
	binary.BigEndian.PutUint32(out[4:], uint32(head+len(data)))
	out[4] = flags
	if vendor != 0 {
		binary.BigEndian.PutUint32(out[8:], vendor)
	}
	out = append(out, data...)
	for len(out)%4 != 0 {
		out = append(out, 0)
	}
	return out
}

// avps reads them: code and vendor to data.
func avps(b []byte) map[[2]uint32][]byte {
	out := map[[2]uint32][]byte{}
	for len(b) >= 8 {
		code := binary.BigEndian.Uint32(b)
		n := int(binary.BigEndian.Uint32(b[4:]) & 0xffffff)
		flags := b[4]
		head, vendor := 8, uint32(0)
		if flags&avpVendor != 0 {
			if len(b) < 12 {
				break
			}
			head, vendor = 12, binary.BigEndian.Uint32(b[8:])
		}
		if n < head || n > len(b) {
			break
		}
		out[[2]uint32{code, vendor}] = b[head:n]
		n = (n + 3) &^ 3
		if n > len(b) {
			break
		}
		b = b[n:]
	}
	return out
}

// TTLS: the user name and the password as AVPs, as PAP or as MSCHAPv2.
func ttls(conn *tls.Conn, cfg Config) error {
	msg := avp(avpUserName, 0, []byte(cfg.Identity))
	var expect string
	var ident byte
	if cfg.Method == "ttls-pap" {
		password := []byte(cfg.Password)
		for len(password)%16 != 0 || len(password) == 0 {
			password = append(password, 0)
		}
		msg = append(msg, avp(avpUserPassword, 0, password)...)
	} else {
		material, err := connState(conn).ExportKeyingMaterial("ttls challenge", nil, 17)
		if err != nil {
			return errorf("the server's TLS gives no keying material (no extended master secret): %v", err)
		}
		auth, peer := material[:16], random(16)
		ident = material[16]
		nt := ntResponse(auth, peer, cfg.Identity, cfg.Password)
		response := append(append(append([]byte{ident, 0}, peer...), make([]byte, 8)...), nt...)
		msg = append(msg, avp(avpChallenge, vendorMicrosoft, auth)...)
		msg = append(msg, avp(avpResponse, vendorMicrosoft, response)...)
		expect = authenticatorResponse(auth, peer, nt, cfg.Identity, cfg.Password)
	}
	if _, err := conn.Write(msg); err != nil {
		return err
	}
	buf := make([]byte, 16384)
	for {
		n, err := conn.Read(buf)
		if err != nil {
			return err
		}
		got := avps(buf[:n])
		if s, ok := got[[2]uint32{avpSuccess, vendorMicrosoft}]; ok && expect != "" {
			if len(s) < 1 || s[0] != ident || !bytes.HasPrefix(s[1:], []byte(expect)) {
				return errors.New("the server could not prove it knows the password: it may not be the company's")
			}
			expect = ""
		}
		// Nothing more to say: an empty answer, and the server says Success outside.
	}
}

func connState(c *tls.Conn) *tls.ConnectionState { cs := c.ConnectionState(); return &cs }
