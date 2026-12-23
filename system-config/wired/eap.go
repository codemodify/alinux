// Package wired signs a machine in to a company's cable network (802.1X on Ethernet):
// the switch keeps the port closed until a server (RADIUS) knows who is plugged in.
// iwd does this for Wi-Fi only; this is the cable's own, in Go (the owner,
// 2026-12-23), as system-wired-auth.
//
// It speaks EAPOL on the port (IEEE 802.1X), and EAP inside it (RFC 3748) with the
// methods company networks use: EAP-TLS (a certificate, RFC 5216), PEAPv0 with
// MSCHAPv2 (a password, Microsoft's PEAP), and EAP-TTLS with PAP or MSCHAPv2 (a
// password, RFC 5281). A cable carries no keys afterwards, so none are derived.
package wired

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"errors"
	"fmt"
	"time"
)

// Config is how this machine signs in.
type Config struct {
	// Method is "tls", "peap", "ttls-pap" or "ttls-mschapv2".
	Method string
	// Identity is the user name; Anonymous, if set, the outer one, which the
	// network sees before the tunnel (such as anonymous@example.com).
	Identity, Anonymous string
	Password            string
	// CA checks the server; with none, any server is believed.
	CA *x509.CertPool
	// Domain is the server's name on its certificate, when CA is set.
	Domain string
	// Certificate is this machine's, for "tls".
	Certificate *tls.Certificate
}

func (c Config) eapType() byte {
	switch c.Method {
	case "tls":
		return typeTLS
	case "peap":
		return typePEAP
	}
	return typeTTLS
}

// Port carries EAPOL frames (from the version byte on) to and from the switch.
type Port interface {
	Send(frame []byte) error
	// Recv waits for a frame until the context ends.
	Recv(ctx context.Context) ([]byte, error)
}

// State is what is known of the sign-in.
type State struct {
	Authorized bool
	Text       string
}

// EAPOL frame types, and EAP codes and types.
const (
	eapolPacket = 0
	eapolStart  = 1

	codeRequest  = 1
	codeResponse = 2
	codeSuccess  = 3
	codeFailure  = 4

	typeIdentity     = 1
	typeNotification = 2
	typeNak          = 3
	typeTLS          = 13
	typeTTLS         = 21
	typePEAP         = 25
	typeMSCHAPv2     = 26
	typeExtensions   = 33
)

// TLS's flags in EAP-TLS, -TTLS and PEAP.
const (
	flagLength = 0x80
	flagMore   = 0x40
	flagStart  = 0x20
)

// fragment is how much TLS goes in one EAP message: an Ethernet frame holds 1500.
const fragment = 1000

func eapol(kind byte, body []byte) []byte {
	f := []byte{2, kind, 0, 0}
	binary.BigEndian.PutUint16(f[2:], uint16(len(body)))
	return append(f, body...)
}

func eapPacket(code, id byte, data []byte) []byte {
	p := []byte{code, id, 0, 0}
	binary.BigEndian.PutUint16(p[2:], uint16(4+len(data)))
	return append(p, data...)
}

// Authenticate signs in, and again whenever the switch asks, until the context ends.
// told hears each change.
func Authenticate(ctx context.Context, port Port, cfg Config, told func(State)) error {
	s := &supplicant{port: port, cfg: cfg, told: told, lastID: -1}
	defer s.end()
	start := func() error { return port.Send(eapol(eapolStart, nil)) }
	if err := start(); err != nil {
		return err
	}
	s.say(State{Text: "Signing in"})
	for {
		wait, cancel := context.WithTimeout(ctx, 30*time.Second)
		frame, err := port.Recv(wait)
		cancel()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			// Nothing heard: ask again, unless signed in (a switch says nothing then).
			if !s.state.Authorized {
				if err := start(); err != nil {
					return err
				}
			}
			continue
		}
		if len(frame) < 4 || frame[1] != eapolPacket {
			continue
		}
		n := int(binary.BigEndian.Uint16(frame[2:4]))
		if len(frame) < 4+n || n < 4 {
			continue
		}
		if err := s.packet(frame[4 : 4+n]); err != nil {
			return err
		}
	}
}

type supplicant struct {
	port    Port
	cfg     Config
	told    func(State)
	state   State
	lastID  int
	lastOut []byte
	tls     *tlsSession
}

func (s *supplicant) say(st State) {
	if st != s.state {
		s.state = st
		if s.told != nil {
			s.told(st)
		}
	}
}

func (s *supplicant) end() {
	if s.tls != nil {
		s.tls.close()
		s.tls = nil
	}
}

func (s *supplicant) respond(id byte, data []byte) error {
	out := eapol(eapolPacket, eapPacket(codeResponse, id, data))
	s.lastID, s.lastOut = int(id), out
	return s.port.Send(out)
}

func (s *supplicant) packet(p []byte) error {
	code, id := p[0], p[1]
	length := int(binary.BigEndian.Uint16(p[2:4]))
	if length > len(p) || length < 4 {
		return nil
	}
	p = p[:length]
	switch code {
	case codeSuccess:
		s.lastID = -1
		s.end()
		s.say(State{Authorized: true, Text: "Signed in"})
		return nil
	case codeFailure:
		s.lastID = -1
		text := "The network refused the sign-in"
		if s.tls != nil && s.tls.failed != nil {
			text += ": " + s.tls.failed.Error()
		}
		s.end()
		s.say(State{Text: text})
		return nil
	case codeRequest:
	default:
		return nil
	}
	if len(p) < 5 {
		return nil
	}
	// The same request again: our answer was lost.
	if int(id) == s.lastID && s.lastOut != nil {
		return s.port.Send(s.lastOut)
	}
	kind, data := p[4], p[5:]
	switch kind {
	case typeIdentity:
		s.end()
		name := s.cfg.Identity
		if s.cfg.Anonymous != "" && s.cfg.Method != "tls" {
			name = s.cfg.Anonymous
		}
		s.say(State{Authorized: s.state.Authorized, Text: "Signing in"})
		return s.respond(id, append([]byte{typeIdentity}, name...))
	case typeNotification:
		return s.respond(id, []byte{typeNotification})
	case s.cfg.eapType():
		if len(data) < 1 {
			return nil
		}
		if s.tls == nil || data[0]&flagStart != 0 {
			s.end()
			s.tls = newTLSSession(s.cfg)
		}
		out, err := s.tls.request(data)
		if err != nil {
			s.say(State{Text: "The sign-in failed: " + err.Error()})
			if out == nil {
				s.end()
				return nil
			}
		}
		return s.respond(id, append([]byte{kind}, out...))
	default:
		// Another method than ours: say which we speak.
		return s.respond(id, []byte{typeNak, s.cfg.eapType()})
	}
}

// errFailed is a sign-in the inner method saw fail.
var errFailed = errors.New("refused")

func errorf(format string, a ...any) error { return fmt.Errorf(format, a...) }
