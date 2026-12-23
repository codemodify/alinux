package devices

import (
	"cmp"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// InputDevice is a device that people type, point or touch with, as the kernel
// offers it under /dev/input.
type InputDevice struct {
	Event   string // "event5"
	Name    string // "Logitech USB Optical Mouse"
	Vendor  string // four lowercase hexadecimal digits
	Product string
	Bus     string // "usb", "bluetooth", "ps2", "i2c", ...
	Kind    string // "keyboard", "mouse", "touchpad", "touchscreen", "tablet", "controller", "keys"; "" for a switch or a speaker
}

// Properties are what device files match an input device by.
func (d InputDevice) Properties() map[string]string {
	return properties("Kind", d.Kind, "Model", d.Name, "Vendor", d.Vendor, "Product", d.Product, "Bus", d.Bus, "Event", d.Event)
}

// Inputs lists the input devices.
func (r Root) Inputs() []InputDevice {
	found, _ := filepath.Glob(r.path("sys/class/input/event*"))
	var out []InputDevice
	for _, path := range found {
		if d, ok := r.Input(filepath.Base(path)); ok {
			out = append(out, d)
		}
	}
	// event2 before event10.
	slices.SortFunc(out, func(a, b InputDevice) int {
		return cmp.Or(len(a.Event)-len(b.Event), strings.Compare(a.Event, b.Event))
	})
	return out
}

var inputBuses = map[string]string{"0003": "usb", "0005": "bluetooth", "0011": "ps2", "0018": "i2c", "0019": "host", "0006": "virtual", "001c": "rmi"}

// Input reads one input device by its event name, "event5".
func (r Root) Input(event string) (InputDevice, bool) {
	dir := "sys/class/input/" + filepath.Base(event) + "/device"
	if _, err := os.Stat(r.path(dir)); err != nil || !strings.HasPrefix(filepath.Base(event), "event") {
		return InputDevice{}, false
	}
	bus := hexID(r.line(dir + "/id/bustype"))
	d := InputDevice{Event: filepath.Base(event), Name: r.line(dir + "/name"),
		Vendor: hexID(r.line(dir + "/id/vendor")), Product: hexID(r.line(dir + "/id/product")), Bus: inputBuses[bus]}
	d.Kind = inputKind(bits(r.line(dir+"/capabilities/key")), bits(r.line(dir+"/capabilities/rel")),
		bits(r.line(dir+"/capabilities/abs")), bits(r.line(dir+"/properties")))
	return d, true
}

// bits reads one of the kernel's bitmaps: words in hexadecimal, the highest first.
func bits(s string) *big.Int {
	n := new(big.Int)
	for _, word := range strings.Fields(s) {
		w, ok := new(big.Int).SetString(word, 16)
		if !ok {
			return new(big.Int)
		}
		n.Lsh(n, 64).Or(n, w)
	}
	return n
}

// The kernel's numbers for what a device has (linux/input-event-codes.h).
const (
	relX, relY                = 0, 1
	absX, absY                = 0, 1
	btnMouse                  = 0x110
	btnToolPen, btnToolFinger = 0x140, 0x145
	btnTouch, btnStylus       = 0x14a, 0x14b
	propDirect                = 1
	keyEsc, keyS              = 1, 31
	btnMisc                   = 0x100
	btnJoystick, btnGamepad   = 0x120, 0x130
	btnDigi                   = 0x140
)

// inputKind says what a device is from what it has, as udev's input_id does.
func inputKind(key, rel, abs, props *big.Int) string {
	has := func(n *big.Int, bit int) bool { return n.Bit(bit) == 1 }
	pointsAbsolutely := has(abs, absX) && has(abs, absY)
	switch {
	case has(key, btnToolPen) || has(key, btnStylus):
		return "tablet"
	case pointsAbsolutely && has(props, propDirect) && (has(key, btnTouch) || has(key, btnToolFinger)):
		return "touchscreen"
	case pointsAbsolutely && has(key, btnToolFinger):
		return "touchpad"
	case has(key, btnMouse) && (has(rel, relX) && has(rel, relY) || pointsAbsolutely):
		return "mouse"
	case has(abs, absX) && has(abs, absY) && has(key, btnGamepad):
		return "controller" // a game controller
	case has(abs, absX) && has(abs, absY) && slices.ContainsFunc([]int{btnJoystick, btnJoystick + 1, btnJoystick + 2}, func(b int) bool { return has(key, b) }):
		return "controller" // a joystick, a wheel
	}
	keyboard := true
	for k := keyEsc; k <= keyS; k++ {
		keyboard = keyboard && has(key, k)
	}
	if keyboard {
		return "keyboard"
	}
	for k := 1; k < btnMisc; k++ {
		if has(key, k) {
			return "keys" // a power button, volume keys
		}
	}
	return ""
}
