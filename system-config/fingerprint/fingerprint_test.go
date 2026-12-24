package fingerprint

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	usb "goframework.io/system-usb"
)

func device(vendor, product uint16, class uint8) usb.Device {
	return usb.Device{Bus: 1, Ports: []int{2, 3}, Descriptor: usb.DeviceDescriptor{Vendor: vendor, Product: product},
		Configs: []usb.Config{{Value: 1, Interfaces: []usb.Interface{{Settings: []usb.AltSetting{{Class: class}}}}}}}
}

// Readers are found by their chip's maker and a vendor-specific interface: a Synaptics
// touchpad (HID) and another maker's device are not readers.
func TestFind(t *testing.T) {
	found := Find([]usb.Device{
		device(0x27c6, 0x5395, 0xff), // a Goodix reader
		device(0x06cb, 0x0001, 0x03), // a Synaptics HID device
		device(0x046d, 0xc52b, 0xff), // a receiver of another maker's
	})
	if len(found) != 1 || found[0].Maker != "Goodix" || found[0].Port != "1-2.3" || found[0].Driver != "" {
		t.Fatal(found)
	}
	if found[0].String() != "Goodix reader 27c6:5395 (not supported yet)" {
		t.Error(found[0].String())
	}
}

// The service on its socket, with the virtual reader: a person enrols a finger (a touch
// of another finger between is not counted), it unlocks with that finger and no other,
// it is theirs alone, and it is forgotten.
func TestService(t *testing.T) {
	dir := t.TempDir()
	sock := filepath.Join(dir, "socket")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	v := NewVirtual()
	s := &Service{Store: Store{Folder: filepath.Join(dir, "lib")},
		Readers: func() []Reader { return nil },
		Open:    func() (Device, error) { return v, nil },
		Peer:    PeerUID}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Serve(ctx, l)
	c := Client{Socket: sock}
	touch := func(name string) {
		for !v.Touch(name) {
			time.Sleep(5 * time.Millisecond)
		}
	}

	var stages []int
	done := make(chan error)
	go func() {
		done <- c.Enroll(ctx, "right-index-finger", func(n, of int) {
			if of != 3 {
				t.Errorf("of %d", of)
			}
			stages = append(stages, n)
		})
	}()
	for _, name := range []string{"a", "b", "a", "a"} {
		touch(name)
	}
	if err := <-done; err != nil || !slices.Equal(stages, []int{1, 2, 3}) {
		t.Fatal(stages, err)
	}
	st, err := c.Status(ctx)
	if err != nil || st.Reader != "Virtual reader" || !slices.Equal(st.Fingers, []string{"right-index-finger"}) {
		t.Fatal(st, err)
	}
	if fi, _ := os.Stat(filepath.Join(dir, "lib", itoa(os.Getuid()), "right-index-finger.json")); fi == nil || fi.Mode().Perm() != 0o600 {
		t.Error("the finger is not kept, or not as the person's alone")
	}

	verify := func(name string) (string, error) {
		got := make(chan struct {
			f   string
			err error
		})
		go func() {
			f, err := c.Verify(ctx)
			got <- struct {
				f   string
				err error
			}{f, err}
		}()
		touch(name)
		r := <-got
		return r.f, r.err
	}
	if f, err := verify("a"); err != nil || f != "right-index-finger" {
		t.Fatal(f, err)
	}
	if _, err := verify("z"); !errors.Is(err, ErrNoMatch) {
		t.Fatal("another finger:", err)
	}

	// Waiting for a finger ends when the asker goes.
	short, stop := context.WithTimeout(ctx, 100*time.Millisecond)
	defer stop()
	if _, err := c.Verify(short); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("a wait given up:", err)
	}
	for v.Waiting() > 0 { // until the service has seen the asker go
		time.Sleep(5 * time.Millisecond)
	}
	if f, err := verify("a"); err != nil || f != "right-index-finger" {
		t.Fatal("the reader is not free after a wait given up:", f, err)
	}

	if os.Getuid() != 0 {
		other := 4242
		if err := c.Ask(ctx, Request{Op: "status", User: &other}, nil); err == nil || err.Error() != errDenied.Error() {
			t.Error("another person's fingers:", err)
		}
	}
	if err := c.Delete(ctx, ""); err != nil {
		t.Fatal(err)
	}
	if st, _ := c.Status(ctx); len(st.Fingers) != 0 {
		t.Error("forgotten fingers stay", st.Fingers)
	}
	if err := c.Enroll(ctx, "a-toe", nil); err == nil {
		t.Error("no such finger")
	}
}

// With no service, there is no reader.
func TestNoService(t *testing.T) {
	_, err := Client{Socket: filepath.Join(t.TempDir(), "none")}.Status(context.Background())
	if !errors.Is(err, ErrNoReader) {
		t.Fatal(err)
	}
}

func itoa(n int) string { return strconv.Itoa(n) }

// forgetful is the virtual reader, counting what it is told to forget.
type forgetful struct {
	*Virtual
	mu     sync.Mutex
	forgot [][]byte
}

func (f *forgetful) Forget(_ context.Context, t []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.forgot = append(f.forgot, t)
	return nil
}

// A finger enrolled again: the old template goes from the reader.
func TestEnrollAgain(t *testing.T) {
	dir := t.TempDir()
	sock := filepath.Join(dir, "socket")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	f := &forgetful{Virtual: NewVirtual()}
	s := &Service{Store: Store{Folder: filepath.Join(dir, "lib")},
		Readers: func() []Reader { return nil },
		Open:    func() (Device, error) { return f, nil },
		Peer:    PeerUID}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Serve(ctx, l)
	c := Client{Socket: sock}
	for round, name := range []string{"a", "b"} {
		done := make(chan error)
		go func() { done <- c.Enroll(ctx, "left-thumb", func(int, int) {}) }()
		for range 3 {
			for !f.Touch(name) {
				time.Sleep(5 * time.Millisecond)
			}
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		f.mu.Lock()
		if len(f.forgot) != round {
			t.Errorf("round %d: forgot %q", round, f.forgot)
		}
		f.mu.Unlock()
	}
}
