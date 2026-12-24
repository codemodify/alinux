package linux

import (
	"encoding/binary"
	"errors"
	"fmt"
	"syscall"
)

// setRegulatory asks the kernel to use the radio rules of a country (two capital
// letters), through nl80211 as iw does: its channels and powers come from the
// regulatory database. Root only.
func setRegulatory(country string) error {
	fd, err := syscall.Socket(syscall.AF_NETLINK, syscall.SOCK_RAW|syscall.SOCK_CLOEXEC, netlinkGeneric)
	if err != nil {
		return fmt.Errorf("Wi-Fi country: %w", err)
	}
	defer syscall.Close(fd)
	if err = syscall.Bind(fd, &syscall.SockaddrNetlink{Family: syscall.AF_NETLINK}); err != nil {
		return fmt.Errorf("Wi-Fi country: %w", err)
	}
	reply, err := talk(fd, genlControl, ctrlGetFamily, 1, attribute(ctrlFamilyName, "nl80211\x00"))
	if err != nil {
		return fmt.Errorf("Wi-Fi country: the kernel has no Wi-Fi: %w", err)
	}
	family := uint16(0)
	for kind, data := range attributes(reply) {
		if kind == ctrlFamilyID && len(data) >= 2 {
			family = binary.NativeEndian.Uint16(data)
		}
	}
	if family == 0 {
		return errors.New("Wi-Fi country: the kernel did not name nl80211")
	}
	if _, err = talk(fd, family, nl80211ReqSetReg, 0, attribute(nl80211RegAlpha2, country+"\x00")); err != nil {
		return fmt.Errorf("Wi-Fi country %s: %w", country, err)
	}
	return nil
}

const (
	netlinkGeneric   = 16
	genlControl      = 0x10
	ctrlGetFamily    = 3
	ctrlFamilyID     = 1
	ctrlFamilyName   = 2
	nl80211ReqSetReg = 27 // NL80211_CMD_REQ_SET_REG; 26 is SET_REG, which wants whole rules
	nl80211RegAlpha2 = 33
	nlmsgError       = 2
	nlmRequest       = 1
	nlmAck           = 4
)

func attribute(kind uint16, value string) []byte {
	b := make([]byte, 4, 4+len(value)+3)
	binary.NativeEndian.PutUint16(b, uint16(4+len(value)))
	binary.NativeEndian.PutUint16(b[2:], kind)
	b = append(b, value...)
	for len(b)%4 != 0 {
		b = append(b, 0)
	}
	return b
}

// attributes are a generic netlink message's, after its two headers.
func attributes(msg []byte) map[uint16][]byte {
	out := map[uint16][]byte{}
	if len(msg) < 20 {
		return out
	}
	for b := msg[20:]; len(b) >= 4; {
		n := int(binary.NativeEndian.Uint16(b))
		if n < 4 || n > len(b) {
			break
		}
		out[binary.NativeEndian.Uint16(b[2:])&0x3fff] = b[4:n]
		b = b[min((n+3)&^3, len(b)):]
	}
	return out
}

// talk sends one request and returns the answer to it: the message, or nothing for an
// acknowledgement.
func talk(fd int, family uint16, command, version uint8, attrs []byte) ([]byte, error) {
	msg := make([]byte, 20, 20+len(attrs))
	binary.NativeEndian.PutUint32(msg, uint32(20+len(attrs)))
	binary.NativeEndian.PutUint16(msg[4:], family)
	binary.NativeEndian.PutUint16(msg[6:], nlmRequest|nlmAck)
	binary.NativeEndian.PutUint32(msg[8:], 1)
	msg[16], msg[17] = command, version
	msg = append(msg, attrs...)
	if err := syscall.Sendto(fd, msg, 0, &syscall.SockaddrNetlink{Family: syscall.AF_NETLINK}); err != nil {
		return nil, err
	}
	var answer []byte
	buf := make([]byte, 16384)
	for {
		n, _, err := syscall.Recvfrom(fd, buf, 0)
		if err != nil {
			return nil, err
		}
		for b := buf[:n]; len(b) >= 16; {
			size := int(binary.NativeEndian.Uint32(b))
			if size < 16 || size > len(b) {
				return nil, errors.New("a broken netlink answer")
			}
			if binary.NativeEndian.Uint16(b[4:]) == nlmsgError {
				if size < 20 {
					return nil, errors.New("a broken netlink answer")
				}
				if code := int32(binary.NativeEndian.Uint32(b[16:])); code != 0 {
					return nil, syscall.Errno(-code)
				}
				return answer, nil // the acknowledgement comes last
			}
			answer = append([]byte(nil), b[:size]...)
			b = b[min((size+3)&^3, len(b)):]
		}
	}
}
