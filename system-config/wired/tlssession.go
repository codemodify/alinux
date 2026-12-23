package wired

import (
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"time"
)

// tlsSession is one TLS tunnel over EAP. The tunnel's side runs as a plain program in a
// goroutine, reading and writing a connection; each time it waits for the server, what
// it wrote goes out as the answer to the request that came in.
type tlsSession struct {
	cfg    Config
	bridge *bridge
	done   chan outcome
	ended  bool
	failed error // why the tunnel's side ended, if it did badly

	in       []byte // fragments from the server, gathered
	queue    []byte // what is left to send, in fragments
	starting bool   // the queue's first fragment goes next, with the length
}

type outcome struct {
	err error
	out []byte
}

func newTLSSession(cfg Config) *tlsSession {
	return &tlsSession{cfg: cfg, bridge: newBridge(), done: make(chan outcome, 1)}
}

func (t *tlsSession) close() { t.bridge.close() }

// request takes one EAP request of the method (its flags and data) and gives the answer.
func (t *tlsSession) request(data []byte) ([]byte, error) {
	flags, rest := data[0], data[1:]
	version := byte(0) // PEAPv0, and TTLS version 0
	if flags&flagStart != 0 {
		go t.run()
		return t.exchange(nil)
	}
	if flags&flagLength != 0 {
		if len(rest) < 4 {
			return nil, errors.New("a broken message from the server")
		}
		if total := binary.BigEndian.Uint32(rest); total > 1<<20 {
			return nil, errors.New("too much from the server")
		}
		rest = rest[4:]
	}
	// An empty request while we are sending: the server took a fragment.
	if len(rest) == 0 && len(t.queue) > 0 && flags&flagMore == 0 {
		return t.next(version), nil
	}
	t.in = append(t.in, rest...)
	if len(t.in) > 1<<20 {
		return nil, errors.New("too much from the server")
	}
	if flags&flagMore != 0 {
		return []byte{version}, nil // take the next
	}
	in := t.in
	t.in = nil
	return t.exchange(in)
}

// exchange hands the server's bytes to the tunnel's side, and takes what it answers.
func (t *tlsSession) exchange(in []byte) ([]byte, error) {
	if t.ended {
		return []byte{0}, nil
	}
	if in != nil {
		select {
		case t.bridge.in <- in:
		case r := <-t.done:
			return t.finish(r)
		}
	}
	select {
	case out := <-t.bridge.flush:
		t.queue, t.starting = out, true
	case r := <-t.done:
		return t.finish(r)
	}
	return t.next(0), nil
}

func (t *tlsSession) finish(r outcome) ([]byte, error) {
	t.ended = true
	t.queue, t.starting = r.out, true
	if r.err != nil && !errors.Is(r.err, io.EOF) {
		// What TLS wrote last is its alert: the server hears why, and ends it.
		t.failed = r.err
		return t.next(0), r.err
	}
	return t.next(0), nil
}

// next is the next fragment to send; only flags when nothing is left.
func (t *tlsSession) next(version byte) []byte {
	if len(t.queue) == 0 {
		return []byte{version}
	}
	if len(t.queue) <= fragment {
		out := append([]byte{version}, t.queue...)
		t.queue = nil
		return out
	}
	out := []byte{version | flagMore}
	if t.starting {
		out = []byte{version | flagMore | flagLength, 0, 0, 0, 0}
		binary.BigEndian.PutUint32(out[1:], uint32(len(t.queue)))
		t.starting = false
	}
	out = append(out, t.queue[:fragment]...)
	t.queue = t.queue[fragment:]
	return out
}

// run is the tunnel's side: the handshake, then what the method says inside.
func (t *tlsSession) run() {
	conn := tls.Client(t.bridge, t.tlsConfig())
	err := conn.Handshake()
	if err == nil {
		switch t.cfg.Method {
		case "tls":
			_, err = conn.Read(make([]byte, 1)) // nothing comes: the server says Success outside
		case "peap":
			err = peap(conn, t.cfg)
		case "ttls-pap", "ttls-mschapv2":
			err = ttls(conn, t.cfg)
		}
	}
	t.done <- outcome{err: err, out: t.bridge.take()}
}

func (t *tlsSession) tlsConfig() *tls.Config {
	c := &tls.Config{
		MinVersion: tls.VersionTLS10, MaxVersion: tls.VersionTLS12,
		// The server is checked here, by the company's CA and the name on its
		// certificate, not as a web site is.
		InsecureSkipVerify: true,
		VerifyConnection: func(cs tls.ConnectionState) error {
			if t.cfg.CA == nil {
				return nil
			}
			if len(cs.PeerCertificates) == 0 {
				return errors.New("the server shows no certificate")
			}
			inter := x509.NewCertPool()
			for _, c := range cs.PeerCertificates[1:] {
				inter.AddCert(c)
			}
			_, err := cs.PeerCertificates[0].Verify(x509.VerifyOptions{Roots: t.cfg.CA, Intermediates: inter,
				DNSName: t.cfg.Domain, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageAny}})
			if err != nil {
				return errorf("the server is not the company's: %v", err)
			}
			return nil
		},
	}
	if t.cfg.Certificate != nil {
		c.Certificates = []tls.Certificate{*t.cfg.Certificate}
	}
	return c
}

// bridge is the connection the tunnel's side sees. What it writes waits; when it reads
// with nothing come yet, what it wrote is handed over (flush), and it waits for the
// server's next bytes (in).
type bridge struct {
	in      chan []byte
	flush   chan []byte
	closed  chan struct{}
	out     []byte
	pending []byte
}

func newBridge() *bridge {
	return &bridge{in: make(chan []byte), flush: make(chan []byte), closed: make(chan struct{})}
}

func (b *bridge) Read(p []byte) (int, error) {
	if len(b.pending) == 0 {
		out := b.out
		b.out = nil
		select {
		case b.flush <- out:
		case <-b.closed:
			return 0, io.EOF
		}
		select {
		case d := <-b.in:
			b.pending = d
		case <-b.closed:
			return 0, io.EOF
		}
	}
	n := copy(p, b.pending)
	b.pending = b.pending[n:]
	return n, nil
}

func (b *bridge) Write(p []byte) (int, error) {
	b.out = append(b.out, p...)
	return len(p), nil
}

// take is what was written and not handed over, once the tunnel's side ended.
func (b *bridge) take() []byte { out := b.out; b.out = nil; return out }

func (b *bridge) close() {
	select {
	case <-b.closed:
	default:
		close(b.closed)
	}
}

func (b *bridge) Close() error                     { return nil }
func (b *bridge) LocalAddr() net.Addr              { return eapAddr{} }
func (b *bridge) RemoteAddr() net.Addr             { return eapAddr{} }
func (b *bridge) SetDeadline(time.Time) error      { return nil }
func (b *bridge) SetReadDeadline(time.Time) error  { return nil }
func (b *bridge) SetWriteDeadline(time.Time) error { return nil }

type eapAddr struct{}

func (eapAddr) Network() string { return "eap" }
func (eapAddr) String() string  { return "eap" }

func random(n int) []byte {
	b := make([]byte, n)
	rand.Read(b)
	return b
}
