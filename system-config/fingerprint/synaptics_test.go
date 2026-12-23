package fingerprint

import (
	"context"
	"encoding/binary"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	usb "goframework.io/system-usb"
)

// sensor plays a Synaptics reader: it keeps fingers by id and answers each BMKT command
// with the replies a real one gives, the first at once, the rest after an interrupt.
type sensor struct {
	mu      sync.Mutex
	stored  [][]byte
	queue   [][]byte // replies waiting to be read
	pending [][]byte // replies the next async read brings
	ready   chan struct{}
	touch   chan []byte // a finger: its id, or nil for one the chip does not know
	bad     bool        // the next touch is a bad one
	busy    bool        // init answers busy once
	sent    []byte      // the ids of the commands, in order
	closed  bool
}

func newSensor() *sensor {
	return &sensor{ready: make(chan struct{}, 16), touch: make(chan []byte, 16)}
}

func msg(seq, id byte, payload ...byte) []byte {
	return append([]byte{0, 0, 0xfe, seq, id, byte(len(payload))}, payload...)
}

func fail(seq, id byte, code int) []byte {
	return msg(seq, id, byte(code>>8), byte(code))
}

func (s *sensor) Bulk(ctx context.Context, ep uint8, buf []byte, _ time.Duration) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch ep {
	case synRequest:
		switch buf[0] {
		case synGetVersion:
			v := make([]byte, 2+20)
			binary.LittleEndian.PutUint32(v[6:], 4242)
			v[10], v[11] = 10, 1
			s.queue = append(s.queue, v)
		case synAsyncRead:
			if len(s.pending) > 0 {
				s.queue = append(s.queue, s.pending[0])
				s.pending = s.pending[1:]
			}
		case synACE:
			s.answer(buf[2], buf[3], buf[5:5+int(buf[4])])
		}
		return len(buf), nil
	case synReply:
		if len(s.queue) == 0 {
			return 0, usb.ErrTimeout
		}
		n := copy(buf, s.queue[0])
		s.queue = s.queue[1:]
		return n, nil
	}
	return 0, usb.ErrNotFound
}

// later puts a reply behind an interrupt.
func (s *sensor) later(m []byte) {
	s.pending = append(s.pending, m)
	s.ready <- struct{}{}
}

func (s *sensor) answer(seq, id byte, payload []byte) {
	s.sent = append(s.sent, id)
	switch id {
	case bmktInit:
		if s.busy {
			s.busy = false
			s.queue = append(s.queue, fail(seq, bmktInitFail, bmktBusy))
			return
		}
		s.queue = append(s.queue, msg(seq, bmktInitOK, 0))
	case bmktCancel:
		s.pending = nil
		s.queue = append(s.queue, msg(seq, bmktCancelOK))
	case bmktPowerDown:
		s.queue = append(s.queue, msg(seq, bmktPowerDownOK))
	case bmktEnroll:
		s.queue = append(s.queue, msg(seq, bmktEnrollReady))
		go func(id []byte) { // the touches come
			for p := 25; p <= 100; p += 25 {
				if _, ok := <-s.touch; !ok {
					return
				}
				s.mu.Lock()
				s.later(msg(0, bmktFingerNews, 1))
				s.later(msg(seq, bmktEnrollReport, byte(p)))
				if p == 100 {
					s.stored = append(s.stored, id)
					s.later(msg(seq, bmktEnrollOK, append([]byte{1}, id...)...))
				}
				s.mu.Unlock()
			}
		}(slices.Clone(payload[2:]))
	case bmktIdentify:
		s.queue = append(s.queue, msg(seq, bmktIDReady))
		go func() {
			f, ok := <-s.touch
			if !ok {
				return
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			s.later(msg(seq, bmktCaptured))
			switch {
			case s.bad:
				s.bad = false
				s.later(fail(seq, bmktIDFail, bmktBadTouch))
			case f != nil && slices.ContainsFunc(s.stored, func(t []byte) bool { return string(t) == string(f) }):
				s.later(msg(seq, bmktIDOK, append([]byte{90, 5, 1}, f...)...))
			default:
				s.later(fail(seq, bmktIDFail, bmktNoMatch))
			}
		}()
	case bmktDelete:
		i := slices.IndexFunc(s.stored, func(t []byte) bool { return string(t) == string(payload[1:]) })
		if i < 0 {
			s.queue = append(s.queue, fail(seq, bmktDeleteFail, bmktNoRecord))
			return
		}
		s.stored = slices.Delete(s.stored, i, i+1)
		s.queue = append(s.queue, msg(seq, bmktDeleteOK))
	}
}

func (s *sensor) Interrupt(ctx context.Context, _ uint8, buf []byte) (int, error) {
	select {
	case <-s.ready:
		buf[0] = synAsyncPending
		return 7, nil
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

func (s *sensor) Close() error { s.closed = true; return nil }

func TestSynaptics(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	sn := newSensor()
	sn.busy = true // left busy by someone: cancelled, then started
	d, err := openSynaptics(ctx, sn, "Synaptics reader 06cb:0123")
	if err != nil {
		t.Fatal(err)
	}
	if d.Firmware() != "10.1 build 4242" {
		t.Errorf("firmware %q", d.Firmware())
	}

	var stages []int
	for range 4 {
		sn.touch <- []byte{}
	}
	id, err := d.Enroll(ctx, func(done int) { stages = append(stages, done) })
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(stages, []int{1, 2, 3, 4, 5, 6, 7, 8}) || len(id) == 0 {
		t.Errorf("stages %v, id %q", stages, id)
	}

	other := []byte("alinux-other")
	sn.touch <- id
	if i, err := d.Verify(ctx, [][]byte{other, id}); err != nil || i != 1 {
		t.Errorf("the enrolled finger: %d %v", i, err)
	}
	sn.touch <- nil
	if _, err := d.Verify(ctx, [][]byte{id}); !errors.Is(err, ErrNoMatch) {
		t.Errorf("an unknown finger: %v", err)
	}
	sn.mu.Lock()
	sn.bad = true
	sn.mu.Unlock()
	sn.touch <- id
	if _, err := d.Verify(ctx, [][]byte{id}); !errors.Is(err, ErrRetry) {
		t.Errorf("a bad touch: %v", err)
	}
	sn.touch <- id
	if _, err := d.Verify(ctx, [][]byte{other}); !errors.Is(err, ErrNoMatch) {
		t.Errorf("someone else's finger on the chip: %v", err)
	}

	// Given up while waiting for a finger: the reader is told to stop.
	quick, stop := context.WithTimeout(ctx, 100*time.Millisecond)
	_, err = d.Verify(quick, [][]byte{id})
	stop()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("given up: %v", err)
	}
	sn.mu.Lock()
	if sn.sent[len(sn.sent)-1] != bmktCancel {
		t.Errorf("not cancelled: % x", sn.sent)
	}
	sn.mu.Unlock()

	if err := d.Forget(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := d.Forget(ctx, id); err != nil {
		t.Errorf("forgetting one already gone: %v", err)
	}
	if len(sn.stored) != 0 {
		t.Errorf("still stored: %q", sn.stored)
	}
	if err := d.Close(); err != nil || !sn.closed {
		t.Errorf("close: %v", err)
	}
	close(sn.touch)
}

func TestSynapticsDrives(t *testing.T) {
	if !drivers["synaptics"].drives(0x06cb, 0x0123) || drivers["synaptics"].drives(0x06cb, 0x0001) {
		t.Error("the driver's readers")
	}
	if _, err := parseBMKT([]byte{0xfe, 1, 2, 9, 0}); err == nil {
		t.Error("a payload longer than the message")
	}
}
