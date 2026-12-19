// Package devices reads what a Linux machine is made of, from the kernel's own
// files: the processor, the PCI and USB devices with their drivers and names, and
// the loaded kernel modules; and it says, from rules, which packages of drivers the
// machine needs. It only reads, and imports the standard library only.
package devices

import (
	"bufio"
	"cmp"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Device is one PCI or USB device.
type Device struct {
	Bus     string // "pci" or "usb"
	Slot    string // where it is: "0000:00:02.0", "1-2"
	Class   string // the class, its subclass and interface: "030000"; for USB, the first interface's when the device has none
	Vendor  string // four lowercase hexadecimal digits
	Product string // four lowercase hexadecimal digits
	Maker   string // the vendor's name, when the ID lists know it
	Name    string // the product's name, the same
	Drivers []string
	Serial  string `json:",omitempty"` // USB only; not for everyone's eyes
}

// Machine is what is known of the hardware.
type Machine struct {
	CPU      string // the processor's vendor_id: "GenuineIntel"
	CPUModel string
	Devices  []Device
	Modules  []string // loaded kernel modules
}

// Root is put before every file name read: "" or "/" for the running machine, a
// folder of the same shape for tests.
type Root string

func (r Root) path(name string) string { return filepath.Join("/", string(r), name) }

func (r Root) line(name string) string {
	b, _ := os.ReadFile(r.path(name))
	return strings.TrimSpace(string(b))
}

func hexID(s string) string { return strings.ToLower(strings.TrimPrefix(strings.TrimSpace(s), "0x")) }

// Read reads the machine.
func (r Root) Read() (Machine, error) {
	var m Machine
	f, err := os.Open(r.path("proc/cpuinfo"))
	if err != nil {
		return m, err
	}
	s := bufio.NewScanner(f)
	for s.Scan() && (m.CPU == "" || m.CPUModel == "") {
		k, v, _ := strings.Cut(s.Text(), ":")
		switch strings.TrimSpace(k) {
		case "vendor_id":
			m.CPU = cmp.Or(m.CPU, strings.TrimSpace(v))
		case "model name":
			m.CPUModel = cmp.Or(m.CPUModel, strings.TrimSpace(v))
		}
	}
	f.Close()
	names := r.idLists()
	m.Devices = append(r.pci(names), r.usb(names)...)
	b, err := os.ReadFile(r.path("proc/modules"))
	if err != nil {
		return m, err
	}
	for _, line := range strings.Split(string(b), "\n") {
		if f := strings.Fields(line); len(f) > 0 {
			m.Modules = append(m.Modules, f[0])
		}
	}
	slices.Sort(m.Modules)
	return m, nil
}

func (r Root) driver(dir string) string {
	to, err := os.Readlink(r.path(filepath.Join(dir, "driver")))
	if err != nil {
		return ""
	}
	return filepath.Base(to)
}

func (r Root) pci(names *idLists) []Device {
	const at = "sys/bus/pci/devices"
	entries, _ := os.ReadDir(r.path(at))
	var out []Device
	for _, e := range entries {
		dir := filepath.Join(at, e.Name())
		d := Device{Bus: "pci", Slot: e.Name(), Class: hexID(r.line(dir + "/class")),
			Vendor: hexID(r.line(dir + "/vendor")), Product: hexID(r.line(dir + "/device"))}
		if d.Vendor == "" {
			continue
		}
		if driver := r.driver(dir); driver != "" {
			d.Drivers = []string{driver}
		}
		d.Maker, d.Name = names.pci(d.Vendor, d.Product)
		out = append(out, d)
	}
	return out
}

func (r Root) usb(names *idLists) []Device {
	const at = "sys/bus/usb/devices"
	entries, _ := os.ReadDir(r.path(at))
	var out []Device
	for _, e := range entries {
		dir := filepath.Join(at, e.Name())
		vendor := hexID(r.line(dir + "/idVendor"))
		if vendor == "" || strings.Contains(e.Name(), ":") {
			continue // an interface of a device, not a device
		}
		d := Device{Bus: "usb", Slot: e.Name(), Vendor: vendor, Product: hexID(r.line(dir + "/idProduct")),
			Class:  hexID(r.line(dir+"/bDeviceClass")) + hexID(r.line(dir+"/bDeviceSubClass")) + hexID(r.line(dir+"/bDeviceProtocol")),
			Serial: r.line(dir + "/serial")}
		parts, _ := filepath.Glob(r.path(dir + "/" + e.Name() + ":*"))
		slices.Sort(parts)
		for i, part := range parts {
			rel := filepath.Join(dir, filepath.Base(part))
			if i == 0 && strings.HasPrefix(d.Class, "00") {
				d.Class = hexID(r.line(rel+"/bInterfaceClass")) + hexID(r.line(rel+"/bInterfaceSubClass")) + hexID(r.line(rel+"/bInterfaceProtocol"))
			}
			if driver := r.driver(rel); driver != "" && !slices.Contains(d.Drivers, driver) {
				d.Drivers = append(d.Drivers, driver)
			}
		}
		d.Maker, d.Name = names.usb(d.Vendor, d.Product)
		// What the device says of itself is nearer than the lists.
		d.Maker = cmp.Or(r.line(dir+"/manufacturer"), d.Maker)
		d.Name = cmp.Or(r.line(dir+"/product"), d.Name)
		out = append(out, d)
	}
	return out
}

// Hub says whether a USB device is a hub, which people do not think of as a device.
func (d Device) Hub() bool { return d.Bus == "usb" && strings.HasPrefix(d.Class, "09") }

// Kind is what a device is for, in a word, from its class: "display", "network",
// "sound", "storage", "input", "camera", "bluetooth", "printer", "hub"; "" when the
// class says nothing people would know it by.
func (d Device) Kind() string {
	if len(d.Class) < 4 {
		return ""
	}
	class, sub := d.Class[:2], d.Class[2:4]
	if d.Bus == "pci" {
		switch class {
		case "01":
			return "storage"
		case "02":
			return "network"
		case "03":
			return "display"
		case "04":
			return "sound"
		case "09":
			return "input"
		case "0c":
			if sub == "03" {
				return "usb controller"
			}
		case "0d":
			return "wireless"
		}
		return ""
	}
	switch class {
	case "01":
		return "sound"
	case "02", "0a":
		return "network"
	case "03":
		return "input"
	case "06":
		return "camera" // still images
	case "07":
		return "printer"
	case "08":
		return "storage"
	case "09":
		return "hub"
	case "0e":
		return "camera"
	case "e0":
		if sub == "01" {
			return "bluetooth"
		}
		return "wireless"
	}
	return ""
}

// Properties are what device files match a device by.
func (d Device) Properties() map[string]string {
	return properties("Kind", d.Kind(), "Bus", d.Bus, "Slot", d.Slot, "Vendor", d.Vendor, "Product", d.Product,
		"Maker", d.Maker, "Model", d.Name, "Serial", d.Serial, "Driver", strings.Join(d.Drivers, " "))
}
