// Package fingerprint is alinux's own fingerprint service, in place of fprintd (the
// owner, 2026-12-23: fprintd brought polkit back). system-fingerprint finds the readers
// on USB (goframework's system-usb), drives those it has a driver for, keeps each
// person's enrolled fingers, and answers the lock screen and Settings on a socket: a
// person enrols and checks their own fingers only, root anyone's.
//
// Drivers are written against real readers; until one is here, readers are found and
// named but not driven, and a virtual reader (for tests) stands in.
package fingerprint

import (
	"fmt"
	"slices"

	usb "goframework.io/system-usb"
)

// Reader is a fingerprint reader found on USB.
type Reader struct {
	Vendor, Product uint16
	Port            string // the port path, "1-2.3"
	Maker           string // who makes the chip
	Driver          string // the driver that drives it; "" for none yet
}

func (r Reader) String() string {
	s := fmt.Sprintf("%s reader %04x:%04x", r.Maker, r.Vendor, r.Product)
	if r.Driver == "" {
		s += " (not supported yet)"
	}
	return s
}

// makers are the makers of fingerprint chips by USB vendor id. Each also makes other
// things, so a reader is known by a vendor-specific interface besides (class 0xff), as
// fingerprint chips have and touchpads, keyboards and hubs do not.
var makers = map[uint16]string{
	0x27c6: "Goodix",
	0x06cb: "Synaptics",
	0x138a: "Validity",
	0x04f3: "Elan",
	0x1c7a: "Egis",
	0x2808: "FocalTech",
	0x10a5: "FPC",
	0x147e: "UPEK",
	0x08ff: "AuthenTec",
	0x298d: "Next Biometrics",
	0x2541: "Chipsailing",
	0x3274: "Elan",
}

// drivers are the drivers by name, and the readers each drives.
var drivers = map[string]driver{}

type driver struct {
	drives func(vendor, product uint16) bool
	open   func(dev usb.Device) (Device, error)
}

// Find picks the fingerprint readers out of the devices on USB.
func Find(devices []usb.Device) []Reader {
	var out []Reader
	for _, d := range devices {
		maker, ok := makers[d.Vendor()]
		if !ok || !vendorInterface(d) {
			continue
		}
		r := Reader{Vendor: d.Vendor(), Product: d.Product(), Port: d.PortPath(), Maker: maker}
		for name, dr := range drivers {
			if dr.drives(r.Vendor, r.Product) {
				r.Driver = name
			}
		}
		out = append(out, r)
	}
	return out
}

func vendorInterface(d usb.Device) bool {
	return slices.ContainsFunc(d.Configs, func(c usb.Config) bool {
		return slices.ContainsFunc(c.Interfaces, func(i usb.Interface) bool {
			return len(i.Settings) > 0 && i.Settings[0].Class == 0xff
		})
	})
}

// Open opens the first reader among devices that a driver drives: ErrNoReader for none.
func Open(devices []usb.Device) (Device, error) {
	var last error = ErrNoReader
	for _, d := range devices {
		for _, r := range Find([]usb.Device{d}) {
			if r.Driver == "" {
				continue
			}
			dev, err := drivers[r.Driver].open(d)
			if err == nil {
				return dev, nil
			}
			last = fmt.Errorf("%s: %w", r, err)
		}
	}
	return nil, last
}
