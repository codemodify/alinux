package wired

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"errors"
	"math/big"
	"strings"
	"testing"
	"time"
)

// pipePort is one end of a cable between the machine and a switch.
type pipePort struct{ in, out chan []byte }

func (p pipePort) Send(f []byte) error { p.out <- append([]byte(nil), f...); return nil }
func (p pipePort) Recv(ctx context.Context) ([]byte, error) {
	select {
	case f := <-p.in:
		return f, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

type pki struct {
	ca           *x509.CertPool
	server, user tls.Certificate
}

func makePKI(t *testing.T) pki {
	t.Helper()
	caKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	caTmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Company CA"}, NotBefore: time.Now().Add(-time.Hour),
		NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	caDER, _ := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	caCert, _ := x509.ParseCertificate(caDER)
	leaf := func(serial int64, name string, usage x509.ExtKeyUsage) tls.Certificate {
		key, _ := rsa.GenerateKey(rand.Reader, 2048) // large, so its messages are cut in pieces
		tmpl := &x509.Certificate{SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: name}, DNSNames: []string{name},
			NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), ExtKeyUsage: []x509.ExtKeyUsage{usage}, KeyUsage: x509.KeyUsageDigitalSignature}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, caCert, &key.PublicKey, caKey)
		if err != nil {
			t.Fatal(err)
		}
		return tls.Certificate{Certificate: [][]byte{der, caDER}, PrivateKey: key}
	}
	pool := x509.NewCertPool()
	pool.AddCert(caCert)
	return pki{ca: pool, server: leaf(2, "radius.example.com", x509.ExtKeyUsageServerAuth), user: leaf(3, "laptop", x509.ExtKeyUsageClientAuth)}
}

// authenticator is the switch and its RADIUS server, as a test plays them: it asks who
// is there, runs the method's tunnel with a TLS server, and says Success or Failure.
type authenticator struct {
	t        *testing.T
	port     pipePort
	method   byte
	tls      *tls.Config
	inner    func(*tls.Conn) error
	fragment int
	id       byte
}

func (a *authenticator) send(code byte, data []byte) {
	a.id++
	a.port.Send(eapol(eapolPacket, eapPacket(code, a.id, data)))
}

// recv is the machine's next EAP response: its type and data.
func (a *authenticator) recv() (byte, []byte) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	for {
		f, err := a.port.Recv(ctx)
		if err != nil {
			a.t.Fatal("the machine said nothing")
		}
		if f[1] == eapolStart {
			continue
		}
		p := f[4:]
		if p[0] != codeResponse || p[1] != a.id {
			a.t.Fatalf("not an answer to %d: %v", a.id, p[:4])
		}
		return p[4], p[5:]
	}
}

// run signs the machine in once, and says how it ended.
func (a *authenticator) run() error {
	a.send(codeRequest, []byte{typeIdentity})
	if kind, _ := a.recv(); kind != typeIdentity {
		a.t.Fatal("no identity")
	}
	b := newBridge()
	done := make(chan error, 1)
	go func() {
		conn := tls.Server(b, a.tls)
		err := conn.Handshake()
		if err == nil && a.inner != nil {
			err = a.inner(conn)
		}
		done <- err
	}()
	<-b.flush // the server waits for the machine's hello, having said nothing
	a.send(codeRequest, []byte{a.method, flagStart})
	var out []byte
	finished, ok := false, false
	for {
		kind, data := a.recv()
		if kind == typeNak {
			a.send(codeFailure, nil)
			return errors.New("nak")
		}
		flags, rest := data[0], data[1:]
		if flags&flagLength != 0 {
			rest = rest[4:]
		}
		var gathered []byte
		gathered = append(gathered, rest...)
		for flags&flagMore != 0 { // take the machine's fragments
			a.send(codeRequest, []byte{a.method, 0})
			_, data = a.recv()
			flags, rest = data[0], data[1:]
			if flags&flagLength != 0 {
				rest = rest[4:]
			}
			gathered = append(gathered, rest...)
		}
		if len(gathered) > 0 && !finished {
			b.in <- gathered
			select {
			case out = <-b.flush:
			case err := <-done:
				finished, ok, out = true, err == nil, b.take()
				if err != nil {
					a.t.Log("server:", err)
				}
			}
		} else if len(out) == 0 {
			if !finished {
				select {
				case out = <-b.flush:
				case err := <-done:
					finished, ok, out = true, err == nil, b.take()
				}
			}
			if finished && len(out) == 0 {
				b.close()
				if ok {
					a.send(codeSuccess, nil)
					return nil
				}
				a.send(codeFailure, nil)
				return errors.New("refused")
			}
		}
		if finished && len(out) == 0 {
			b.close()
			if ok {
				a.send(codeSuccess, nil)
				return nil
			}
			a.send(codeFailure, nil)
			return errors.New("refused")
		}
		// Our bytes, in fragments, each taken by an empty answer.
		for len(out) > a.fragment {
			msg := []byte{a.method, flagMore | flagLength, 0, 0, 0, 0}
			binary.BigEndian.PutUint32(msg[2:], uint32(len(out)))
			a.send(codeRequest, append(msg, out[:a.fragment]...))
			out = out[a.fragment:]
			if _, d := a.recv(); len(d) != 1 {
				a.t.Fatal("a fragment not taken")
			}
		}
		a.send(codeRequest, append([]byte{a.method, 0}, out...))
		out = nil
	}
}

// sign runs a machine with cfg against the authenticator, and says what it heard.
func sign(t *testing.T, cfg Config, a *authenticator) (State, error) {
	toSwitch, toMachine := make(chan []byte, 16), make(chan []byte, 16)
	a.port = pipePort{in: toSwitch, out: toMachine}
	a.t, a.fragment = t, 300
	states := make(chan State, 16)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go Authenticate(ctx, pipePort{in: toMachine, out: toSwitch}, cfg, func(s State) { states <- s })
	err := a.run()
	deadline := time.After(10 * time.Second)
	var last State
	for {
		select {
		case s := <-states:
			last = s
			if s.Authorized || strings.Contains(s.Text, "refused") || strings.Contains(s.Text, "failed") {
				return last, err
			}
		case <-deadline:
			return last, err
		}
	}
}

func TestEAPTLS(t *testing.T) {
	k := makePKI(t)
	a := &authenticator{method: typeTLS, tls: &tls.Config{Certificates: []tls.Certificate{k.server}, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: k.ca, MaxVersion: tls.VersionTLS12}}
	st, err := sign(t, Config{Method: "tls", Identity: "laptop", CA: k.ca, Domain: "radius.example.com", Certificate: &k.user}, a)
	if err != nil || !st.Authorized {
		t.Fatal(st, err)
	}
	// Another name than the server's: the machine does not believe it.
	st, _ = sign(t, Config{Method: "tls", Identity: "laptop", CA: k.ca, Domain: "other.example.com", Certificate: &k.user},
		&authenticator{method: typeTLS, tls: a.tls})
	if st.Authorized {
		t.Fatal("signed in to a server of another name")
	}
}

// The server side of MSCHAPv2 inside PEAP, for a user and a password.
func peapServer(user, password string) func(*tls.Conn) error {
	return func(c *tls.Conn) error {
		buf := make([]byte, 4096)
		c.Write([]byte{typeIdentity})
		n, err := c.Read(buf)
		if err != nil || buf[0] != typeIdentity || string(buf[1:n]) != user {
			return errors.New("no identity inside")
		}
		auth := random(16)
		ch := append([]byte{typeMSCHAPv2, 1, 7, 0, 0, 16}, auth...)
		ch = append(ch, "radius"...)
		binary.BigEndian.PutUint16(ch[3:], uint16(len(ch)-1))
		c.Write(ch)
		if n, err = c.Read(buf); err != nil {
			return err
		}
		r := buf[:n]
		if r[0] != typeMSCHAPv2 || r[1] != 2 || r[5] != 49 {
			return errors.New("not an MSCHAPv2 response")
		}
		peer, nt := r[6:22], r[30:54]
		if !bytes.Equal(nt, ntResponse(auth, peer, user, password)) {
			c.Write([]byte{typeMSCHAPv2, 4, 7, 0, 4})
			c.Read(buf)
			c.Write(eapPacket(codeRequest, 9, []byte{typeExtensions, 0x80, 0x03, 0, 2, 0, 2}))
			c.Read(buf)
			return errors.New("wrong password")
		}
		c.Write(append([]byte{typeMSCHAPv2, 3, 7, 0, 46}, authenticatorResponse(auth, peer, nt, user, password)+" M=welcome"...))
		if n, err = c.Read(buf); err != nil || !bytes.Equal(buf[:n], []byte{typeMSCHAPv2, 3}) {
			return errors.New("no success answer")
		}
		ext := eapPacket(codeRequest, 9, []byte{typeExtensions, 0x80, 0x03, 0, 2, 0, 1})
		c.Write(ext)
		if n, err = c.Read(buf); err != nil {
			return err
		}
		if ok, _ := result(buf[5:n]); !ok {
			return errors.New("the machine said failure")
		}
		return nil
	}
}

func TestPEAP(t *testing.T) {
	k := makePKI(t)
	server := &tls.Config{Certificates: []tls.Certificate{k.server}, MaxVersion: tls.VersionTLS12}
	cfg := Config{Method: "peap", Identity: "ann", Anonymous: "anonymous@example.com", Password: "s3cret", CA: k.ca, Domain: "radius.example.com"}
	st, err := sign(t, cfg, &authenticator{method: typePEAP, tls: server, inner: peapServer("ann", "s3cret")})
	if err != nil || !st.Authorized {
		t.Fatal(st, err)
	}
	cfg.Password = "wrong"
	st, _ = sign(t, cfg, &authenticator{method: typePEAP, tls: server, inner: peapServer("ann", "s3cret")})
	if st.Authorized {
		t.Fatal("a wrong password signed in")
	}
}

func ttlsServer(user, password string, mschap bool) func(*tls.Conn) error {
	return func(c *tls.Conn) error {
		buf := make([]byte, 4096)
		n, err := c.Read(buf)
		if err != nil {
			return err
		}
		got := avps(buf[:n])
		if string(got[[2]uint32{avpUserName, 0}]) != user {
			return errors.New("not the user")
		}
		if !mschap {
			if string(bytes.TrimRight(got[[2]uint32{avpUserPassword, 0}], "\x00")) != password {
				return errors.New("wrong password")
			}
			return nil
		}
		m, err := connState(c).ExportKeyingMaterial("ttls challenge", nil, 17)
		if err != nil {
			return err
		}
		r := got[[2]uint32{avpResponse, vendorMicrosoft}]
		if !bytes.Equal(got[[2]uint32{avpChallenge, vendorMicrosoft}], m[:16]) || len(r) != 50 || r[0] != m[16] {
			return errors.New("a challenge not from the tunnel")
		}
		peer, nt := r[2:18], r[26:50]
		if !bytes.Equal(nt, ntResponse(m[:16], peer, user, password)) {
			return errors.New("wrong password")
		}
		_, err = c.Write(avp(avpSuccess, vendorMicrosoft, append([]byte{m[16]}, authenticatorResponse(m[:16], peer, nt, user, password)...)))
		return err
	}
}

func TestTTLS(t *testing.T) {
	k := makePKI(t)
	server := &tls.Config{Certificates: []tls.Certificate{k.server}, MaxVersion: tls.VersionTLS12}
	for _, method := range []string{"ttls-pap", "ttls-mschapv2"} {
		cfg := Config{Method: method, Identity: "ann", Password: "s3cret", CA: k.ca, Domain: "radius.example.com"}
		st, err := sign(t, cfg, &authenticator{method: typeTTLS, tls: server, inner: ttlsServer("ann", "s3cret", method == "ttls-mschapv2")})
		if err != nil || !st.Authorized {
			t.Fatal(method, st, err)
		}
		cfg.Password = "wrong"
		st, _ = sign(t, cfg, &authenticator{method: typeTTLS, tls: server, inner: ttlsServer("ann", "s3cret", method == "ttls-mschapv2")})
		if st.Authorized {
			t.Fatal(method, "a wrong password signed in")
		}
	}
}

// A server that asks another method is told which one the machine speaks.
func TestNak(t *testing.T) {
	toSwitch, toMachine := make(chan []byte, 16), make(chan []byte, 16)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go Authenticate(ctx, pipePort{in: toMachine, out: toSwitch}, Config{Method: "peap"}, nil)
	<-toSwitch                                                                  // EAPOL-Start
	toMachine <- eapol(eapolPacket, eapPacket(codeRequest, 5, []byte{4, 1, 2})) // MD5
	f := <-toSwitch
	if !bytes.Equal(f[4:], eapPacket(codeResponse, 5, []byte{typeNak, typePEAP})) {
		t.Fatal(f)
	}
}
