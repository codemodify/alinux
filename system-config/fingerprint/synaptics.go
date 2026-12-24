package fingerprint

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"os"
	"slices"
	"time"

	usb "goframework.io/system-usb"
)

// The Synaptics readers keep fingers on their chip ("match on chip"): enrolling stores a
// template there under an id we give, and a touch is answered with the id it matched.
// The id is the template the service keeps. The protocol was learnt from libfprint's
// synaptics driver (read, not copied): a command goes out on the request endpoint as a
// firmware command (ACE) carrying a BMKT message; the reply comes on the reply endpoint;
// while an operation waits for a finger, the interrupt endpoint says when another reply
// is ready to be read (an async read).

const synapticsVendor = 0x06cb

// synapticsProducts are the readers this protocol drives.
var synapticsProducts = []uint16{
	0x00bd, 0x00c2, 0x00c4, 0x00c6, 0x00df, 0x00e9, 0x00f0, 0x00f9, 0x00fc,
	0x0100, 0x0103, 0x0104, 0x0106, 0x0107, 0x0108, 0x0109, 0x010a, 0x010b, 0x010d, 0x010e,
	0x0123, 0x0124, 0x0126, 0x0129, 0x015f, 0x0168, 0x0169, 0x016c, 0x0173, 0x0174,
	0x019d, 0x019f, 0x01a0, 0x01a4,
}

func init() {
	drivers["synaptics"] = driver{
		drives: func(v, p uint16) bool { return v == synapticsVendor && slices.Contains(synapticsProducts, p) },
		open: func(dev usb.Device) (Device, error) {
			h, err := usb.Open(dev)
			if err != nil {
				return nil, err
			}
			if err := h.Reset(); err != nil { // as the reader's own software does: a clean start
				log.Printf("synaptics: reset: %v", err)
			}
			if err := h.Claim(0); err != nil {
				h.Close()
				return nil, err
			}
			name := fmt.Sprintf("Synaptics reader %04x:%04x", dev.Vendor(), dev.Product())
			var l link = usbLink{h}
			if os.Getenv("SYSTEM_FINGERPRINT_TRACE") == "1" {
				l = traced{l}
			}
			s, err := openSynaptics(context.Background(), l, name)
			if err != nil {
				h.Release(0)
				h.Close()
				return nil, err
			}
			return s, nil
		},
	}
}

// Endpoints, and the firmware commands.
const (
	synRequest   = 0x01
	synReply     = 0x81
	synInterrupt = 0x83

	synGetVersion = 1   // the firmware's version, answered plain
	synACE        = 167 // a BMKT message follows
	synAsyncRead  = 168 // read the reply the interrupt said is waiting

	synAsyncPending = 0x04 // in the interrupt's first byte
	synReplyMax     = 263 + 1 + 2
)

// BMKT messages: 0xFE, a sequence number, the id, the payload's length, the payload.
const (
	bmktCancel     = 0x41
	bmktInit       = 0x11
	bmktEnroll     = 0x51
	bmktIdentify   = 0x61
	bmktDelete     = 0x81
	bmktPowerDown  = 0xa1
	bmktFingerNews = 0x91 // an event: the finger on (1) or off (0)

	bmktInitFail      = 0x12
	bmktInitOK        = 0x13
	bmktCancelOK      = 0x42
	bmktCancelFail    = 0x43
	bmktEnrollReady   = 0x54
	bmktEnrollReport  = 0x55
	bmktEnrollFail    = 0x58
	bmktEnrollOK      = 0x59
	bmktCaptured      = 0x60
	bmktIDReady       = 0x62
	bmktIDFail        = 0x63
	bmktIDOK          = 0x64
	bmktDeleteFail    = 0x82
	bmktDeleteOK      = 0x83
	bmktDeleting      = 0x87
	bmktPowerDownOK   = 0xa2
	bmktPowerDownFail = 0xa3
	bmktGeneralError  = 0xc1
)

// Results in a failure's payload (big-endian).
const (
	bmktBusy          = 102
	bmktDenied        = 103 // init: already initialised
	bmktBadTouch      = 213
	bmktNoMatch       = 404
	bmktFull          = 501
	bmktEmpty         = 502
	bmktNoRecord      = 504
	bmktMaxUserID     = 100
	synapticsStages   = 8
	synapticsIDPrefix = "alinux-"
)

// link is the reader's endpoints: usb.Handle, or a sensor played in a test.
type link interface {
	Bulk(ctx context.Context, ep uint8, buf []byte, timeout time.Duration) (int, error)
	Interrupt(ctx context.Context, ep uint8, buf []byte) (int, error)
	Close() error
}

type usbLink struct{ h *usb.Handle }

func (u usbLink) Bulk(ctx context.Context, ep uint8, buf []byte, timeout time.Duration) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	n, err := u.h.BulkContext(ctx, ep, buf)
	if errors.Is(err, context.DeadlineExceeded) {
		err = usb.ErrTimeout
	}
	return n, err
}

func (u usbLink) Interrupt(ctx context.Context, ep uint8, buf []byte) (int, error) {
	return u.h.InterruptContext(ctx, ep, buf)
}

func (u usbLink) Close() error {
	u.h.Release(0)
	return u.h.Close()
}

// traced logs each transfer, to see what a reader says (SYSTEM_FINGERPRINT_TRACE=1).
type traced struct{ link }

func (t traced) Bulk(ctx context.Context, ep uint8, buf []byte, timeout time.Duration) (int, error) {
	if ep&0x80 == 0 {
		log.Printf("trace: out %#02x % x", ep, buf)
	}
	n, err := t.link.Bulk(ctx, ep, buf, timeout)
	if ep&0x80 != 0 {
		log.Printf("trace: in %#02x % x (%v)", ep, buf[:max(n, 0)], err)
	} else if err != nil {
		log.Printf("trace: out %#02x: %v", ep, err)
	}
	return n, err
}

func (t traced) Interrupt(ctx context.Context, ep uint8, buf []byte) (int, error) {
	n, err := t.link.Interrupt(ctx, ep, buf)
	log.Printf("trace: interrupt %#02x % x (%v)", ep, buf[:max(n, 0)], err)
	return n, err
}

type synaptics struct {
	l       link
	name    string
	seq     byte
	version string // the firmware's, as "major.minor build N"
}

// Firmware is the reader's firmware version.
func (s *synaptics) Firmware() string { return s.version }

type bmkt struct {
	seq, id byte
	payload []byte
}

// result is a failure's code.
func (m bmkt) result() int {
	if len(m.payload) < 2 {
		return -1
	}
	return int(binary.BigEndian.Uint16(m.payload))
}

func (m bmkt) String() string { return fmt.Sprintf("BMKT %#02x (result %d)", m.id, m.result()) }

// complete says the message ends the operation.
func (m bmkt) complete() bool {
	switch m.id {
	case bmktEnrollReady, bmktEnrollReport, bmktCaptured, bmktIDReady, bmktDeleting, bmktFingerNews:
		return false
	}
	return true
}

func parseBMKT(b []byte) (bmkt, error) {
	if len(b) < 4 || b[0] != 0xfe || int(b[3]) > len(b)-4 {
		return bmkt{}, fmt.Errorf("synaptics: a reply that is no BMKT message (% x)", b[:min(len(b), 8)])
	}
	return bmkt{seq: b[1], id: b[2], payload: b[4 : 4+int(b[3])]}, nil
}

// openSynaptics asks the firmware's version, then starts the matching engine.
func openSynaptics(ctx context.Context, l link, name string) (*synaptics, error) {
	s := &synaptics{l: l, name: name}
	var reply []byte
	for try := 0; ; try++ {
		if _, err := l.Bulk(ctx, synRequest, []byte{synGetVersion}, time.Second); err != nil {
			return nil, fmt.Errorf("synaptics: version: %w", err)
		}
		buf := make([]byte, 40)
		n, err := l.Bulk(ctx, synReply, buf, time.Second)
		if err != nil {
			return nil, fmt.Errorf("synaptics: version: %w", err)
		}
		if n < 2 {
			return nil, errors.New("synaptics: version: too short")
		}
		if binary.LittleEndian.Uint16(buf) == 0 {
			reply = buf[2:n]
			break
		}
		if try == 1 {
			return nil, fmt.Errorf("synaptics: version: the reader says %d", binary.LittleEndian.Uint16(buf))
		}
	}
	if len(reply) >= 10 { // build time, build number (both little-endian), major, minor
		s.version = fmt.Sprintf("%d.%d build %d", reply[8], reply[9], binary.LittleEndian.Uint32(reply[4:]))
	}
	for try := 0; ; try++ {
		err := s.command(ctx, bmktInit, nil, func(m bmkt) error {
			switch {
			case m.id == bmktInitOK:
				return nil
			case m.id == bmktInitFail && m.result() == bmktDenied: // already started
				return nil
			case m.id == bmktInitFail && m.result() == bmktBusy && try == 0:
				return errBusy
			}
			return fmt.Errorf("synaptics: starting: %v", m)
		})
		if errors.Is(err, errBusy) {
			s.cancel()
			continue
		}
		if err != nil {
			return nil, err
		}
		return s, nil
	}
}

var errBusy = errors.New("synaptics: busy")

func (s *synaptics) Name() string { return s.name }
func (s *synaptics) Stages() int  { return synapticsStages }

// send writes a BMKT message with the next sequence number (never 0: the reader's own).
func (s *synaptics) send(ctx context.Context, id byte, payload []byte) error {
	s.seq++
	if s.seq == 0 {
		s.seq = 1
	}
	msg := append([]byte{synACE, 0xfe, s.seq, id, byte(len(payload))}, payload...)
	_, err := s.l.Bulk(ctx, synRequest, msg, time.Second)
	return err
}

func (s *synaptics) read(ctx context.Context) (bmkt, error) {
	buf := make([]byte, synReplyMax)
	n, err := s.l.Bulk(ctx, synReply, buf, 5*time.Second)
	if err != nil {
		return bmkt{}, err
	}
	if n < 2 {
		return bmkt{}, errors.New("synaptics: a reply too short")
	}
	return parseBMKT(buf[2:n])
}

// command sends a message and hands each reply to each until one completes the
// operation; between replies it waits on the interrupt endpoint, and on ctx's end asks
// the reader to stop.
func (s *synaptics) command(ctx context.Context, id byte, payload []byte, each func(bmkt) error) error {
	if err := s.send(ctx, id, payload); err != nil {
		return err
	}
	for {
		m, err := s.read(context.WithoutCancel(ctx))
		if err != nil {
			return err
		}
		switch {
		case m.id == bmktCancelOK || m.id == bmktCancelFail:
			return context.Canceled
		case m.seq == 0 && m.id == bmktGeneralError:
			return fmt.Errorf("synaptics: the reader's error %d", m.result())
		case m.seq == 0 || m.id == bmktFingerNews: // the reader's own news
		default:
			if err := each(m); err != nil || m.complete() {
				return err
			}
		}
		if err := s.wait(ctx); err != nil {
			s.cancel()
			return err
		}
	}
}

// wait waits for the interrupt saying a reply is ready, then asks for it.
func (s *synaptics) wait(ctx context.Context) error {
	buf := make([]byte, 8) // the endpoint's packet
	for {
		// Renewed every few seconds: a wait that is never answered is asked again.
		short, stop := context.WithTimeout(ctx, 5*time.Second)
		n, err := s.l.Interrupt(short, synInterrupt, buf)
		stop()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if short.Err() != nil {
				continue
			}
			return err
		}
		if n > 0 && buf[0]&synAsyncPending != 0 {
			_, err := s.l.Bulk(ctx, synRequest, []byte{synAsyncRead}, time.Second)
			return err
		}
	}
}

// cancel stops the reader's operation, and reads replies until it says so.
func (s *synaptics) cancel() {
	ctx, stop := context.WithTimeout(context.Background(), 3*time.Second)
	defer stop()
	if s.send(ctx, bmktCancel, nil) != nil {
		return
	}
	for ctx.Err() == nil {
		m, err := s.read(ctx)
		if err != nil || m.id == bmktCancelOK || m.id == bmktCancelFail {
			return
		}
	}
}

func (s *synaptics) Enroll(ctx context.Context, stage func(done int)) ([]byte, error) {
	var b [12]byte
	rand.Read(b[:])
	id := []byte(synapticsIDPrefix + hex.EncodeToString(b[:]))
	done := 0
	var out []byte
	err := s.command(ctx, bmktEnroll, append([]byte{0, 1}, id...), func(m bmkt) error {
		switch m.id {
		case bmktEnrollReport:
			if len(m.payload) != 1 {
				return errors.New("synaptics: an enrol report with no progress")
			}
			now := (int(m.payload[0])*synapticsStages + 99) / 100
			if m.payload[0] < 100 {
				now = min(now, synapticsStages-1)
			}
			for done < now {
				done++
				stage(done)
			}
		case bmktEnrollOK:
			out = id
		case bmktEnrollFail:
			if m.result() == bmktFull {
				return errors.New("the reader holds no more fingers")
			}
			return fmt.Errorf("synaptics: enrolling failed (%d)", m.result())
		}
		return nil
	})
	if err == nil && out == nil {
		err = errors.New("synaptics: enrolling ended with no finger")
	}
	return out, err
}

func (s *synaptics) Verify(ctx context.Context, templates [][]byte) (int, error) {
	found := -1
	err := s.command(ctx, bmktIdentify, nil, func(m bmkt) error {
		switch m.id {
		case bmktIDOK:
			if len(m.payload) < 3 {
				return errors.New("synaptics: a match with no id")
			}
			found = slices.IndexFunc(templates, func(t []byte) bool { return string(t) == string(m.payload[3:]) })
			if found < 0 {
				return ErrNoMatch // a finger kept on the chip by someone else
			}
		case bmktIDFail:
			switch m.result() {
			case bmktBadTouch:
				return ErrRetry
			case bmktNoMatch, bmktEmpty, bmktNoRecord:
				return ErrNoMatch
			}
			return fmt.Errorf("synaptics: identifying failed (%d)", m.result())
		}
		return nil
	})
	if err != nil {
		return -1, err
	}
	if found < 0 {
		return -1, errors.New("synaptics: identifying ended with no answer")
	}
	return found, nil
}

func (s *synaptics) Forget(ctx context.Context, template []byte) error {
	if len(template) == 0 || len(template) > bmktMaxUserID {
		return nil // not one of this reader's
	}
	return s.command(ctx, bmktDelete, append([]byte{1}, template...), func(m bmkt) error {
		if m.id == bmktDeleteFail && m.result() != bmktEmpty && m.result() != bmktNoRecord {
			return fmt.Errorf("synaptics: forgetting failed (%d)", m.result())
		}
		return nil
	})
}

func (s *synaptics) Close() error {
	ctx, stop := context.WithTimeout(context.Background(), 3*time.Second)
	defer stop()
	s.command(ctx, bmktPowerDown, nil, func(bmkt) error { return nil })
	return s.l.Close()
}
