package linux

import (
	"cmp"
	"context"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/codemodify/alinux/system-config/devices"
	. "github.com/codemodify/alinux/system-config/settings"
)

// hardware tells what the machine is made of. It changes nothing, and leaves out
// serial numbers, as anyone on the machine may read it.
type hardware struct{ h *Host }

func (hardware) About() Area {
	return Area{ID: "hardware", Title: "Hardware", Help: "What this machine is made of, and what is plugged in"}
}

// fact is a text field that is only shown.
func fact(id, title string) Field { return Field{ID: id, Title: title, Kind: Text, ReadOnly: true} }

func (h *Host) line(name string) string { return strings.TrimSpace(h.read(name)) }

func (p hardware) Read(ctx context.Context) ([]Section, error) {
	out := []Section{p.computer()}
	m, err := devices.Root(p.h.Root).Read()
	if err != nil {
		return nil, err
	}
	name := func(d devices.Device) string {
		maker, product := d.Maker, d.Name
		if product == "" {
			product = d.Vendor + ":" + d.Product
		}
		if maker != "" && !strings.HasPrefix(strings.ToLower(product), strings.ToLower(maker)) {
			return maker + " " + product
		}
		return product
	}
	driver := func(d devices.Device) string { return cmp.Or(strings.Join(d.Drivers, ", "), "none") }
	for _, kind := range []struct{ id, title, classes string }{
		{"graphics", "Graphics", "03"}, {"network", "Network cards", "02"}, {"sound", "Sound cards", "0401 0402 0403"}} {
		list := Section{ID: kind.id, Title: kind.title, List: true, Fields: []Field{fact("driver", "Driver")}}
		for _, d := range m.Devices {
			if d.Bus == "pci" && slices.ContainsFunc(strings.Fields(kind.classes), func(c string) bool { return strings.HasPrefix(d.Class, c) }) {
				list.Records = append(list.Records, Record{Key: d.Slot, Title: name(d), Values: Values{"driver": driver(d)}})
			}
		}
		if len(list.Records) > 0 {
			out = append(out, list)
		}
	}
	usb := Section{ID: "usb", Title: "USB", List: true, Fields: []Field{fact("driver", "Driver")}}
	all := Section{ID: "pci", Title: "Everything built in", List: true, Fields: []Field{fact("kind", "Kind"), fact("driver", "Driver")}}
	for _, d := range m.Devices {
		switch {
		case d.Bus == "usb" && !d.Hub():
			usb.Records = append(usb.Records, Record{Key: d.Slot, Title: name(d), Values: Values{"driver": driver(d)}})
		case d.Bus == "pci":
			all.Records = append(all.Records, Record{Key: d.Slot, Title: name(d), Values: Values{"kind": pciKind(d.Class), "driver": driver(d)}})
		}
	}
	if len(usb.Records) > 0 {
		out = append(out, usb)
	}
	return append(out, all), nil
}

// pciKind names a PCI class in words.
func pciKind(class string) string {
	for _, k := range []struct{ prefix, name string }{
		{"0106", "Disk controller"}, {"0108", "Disk controller"}, {"01", "Storage"}, {"0200", "Ethernet"}, {"0280", "Wi-Fi"}, {"02", "Network"},
		{"03", "Graphics"}, {"0403", "Audio"}, {"04", "Multimedia"}, {"05", "Memory"}, {"0600", "Host bridge"}, {"0601", "ISA bridge"},
		{"0604", "PCI bridge"}, {"06", "Bridge"}, {"07", "Communication"}, {"08", "System"}, {"0c03", "USB"}, {"0c05", "SMBus"},
		{"0c", "Serial bus"}, {"0d", "Wireless"}, {"10", "Encryption"}, {"11", "Signal processing"}, {"12", "Accelerator"}} {
		if strings.HasPrefix(class, k.prefix) {
			return k.name
		}
	}
	return "Other"
}

func (hardware) Apply(_ context.Context, c Change) (*Request, error) { return nil, wrongRequest(c) }

func (p hardware) computer() Section {
	s := Section{ID: "computer", Title: "Computer"}
	v := Values{}
	add := func(id, title, value string) {
		if value != "" {
			s.Fields, v[id] = append(s.Fields, fact(id, title)), value
		}
	}
	const dmi = "sys/class/dmi/id/"
	add("maker", "Made by", filled(p.h.line(dmi+"sys_vendor")))
	// Some makers keep the name people know in the version.
	model, version := filled(p.h.line(dmi+"product_name")), filled(p.h.line(dmi+"product_version"))
	if version != "" && !strings.Contains(model, version) && len(version) > 3 {
		model += " (" + version + ")"
	}
	add("model", "Model", model)
	firmware := p.h.line(dmi + "bios_version")
	if date := p.h.line(dmi + "bios_date"); firmware != "" && date != "" {
		firmware += ", " + date
	}
	add("firmware", "Firmware", firmware)
	processor, cores := "", map[string]bool{}
	physical := ""
	for _, line := range strings.Split(p.h.read("proc/cpuinfo"), "\n") {
		key, value, _ := strings.Cut(line, ":")
		switch value = strings.TrimSpace(value); strings.TrimSpace(key) {
		case "model name":
			processor = cmp.Or(processor, value)
		case "physical id":
			physical = value
		case "core id":
			cores[physical+"/"+value] = true
		}
	}
	add("processor", "Processor", processor)
	threads := strconv.Itoa(runtime.NumCPU()) + " at once"
	if len(cores) > 0 {
		threads = strconv.Itoa(len(cores)) + ", running " + threads
	}
	add("cores", "Cores", threads)
	add("memory", "Memory", p.h.memory())
	s.Records = single(v)
	return s
}

// filled is what the firmware says of the machine, or nothing for the words a board's
// maker leaves when no one filled them in ("Default string", "To be filled by O.E.M.").
func filled(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "default string", "to be filled by o.e.m.", "system product name", "system manufacturer",
		"system version", "not applicable", "not specified", "none", "n/a", "0123456789", "x.x", "1.0":
		return ""
	}
	return s
}

func (h *Host) memory() string {
	for _, line := range strings.Split(h.read("proc/meminfo"), "\n") {
		if f := strings.Fields(line); len(f) > 1 && f[0] == "MemTotal:" {
			kib, _ := strconv.ParseInt(f[1], 10, 64)
			return size(kib << 10)
		}
	}
	return ""
}
