package linux

import (
	"os"
	"strings"
	"testing"

	. "github.com/codemodify/alinux/system-config/settings"
)

func TestHardware(t *testing.T) {
	const at, pci = "sys/bus/usb/devices/", "sys/bus/pci/devices/"
	h, _ := host(t, map[string]string{
		"sys/class/dmi/id/sys_vendor": "Maker\n", "sys/class/dmi/id/product_name": "20XX\n", "sys/class/dmi/id/product_version": "Thin Book 7\n",
		"sys/class/dmi/id/product_serial": "SECRET\n",
		"proc/cpuinfo":                    "model name\t: Fast CPU\nphysical id\t: 0\ncore id\t: 0\n\nmodel name\t: Fast CPU\nphysical id\t: 0\ncore id\t: 0\n\nphysical id\t: 0\ncore id\t: 1\n",
		"proc/meminfo":                    "MemTotal: 16777216 kB\n",
		at + "usb1/idVendor":              "1d6b", at + "usb1/bDeviceClass": "09",
		at + "1-2/idVendor": "046d", at + "1-2/bDeviceClass": "00", at + "1-2/manufacturer": "Logi", at + "1-2/product": "Logi Mouse",
		at + "1-3/idVendor": "1234", at + "1-3/idProduct": "5678", at + "1-3/serial": "SECRET",
		at + "1-2/1-2:1.0/x":       "",
		"proc/modules":             "i915 1 0 - Live 0x0\n",
		pci + "0000:00:02.0/class": "0x030000\n", pci + "0000:00:02.0/vendor": "0x8086\n", pci + "0000:00:02.0/device": "0x9a49\n",
		pci + "0000:00:14.3/class": "0x028000\n", pci + "0000:00:14.3/vendor": "0x8086\n", pci + "0000:00:14.3/device": "0xa0f0\n",
		"usr/share/hwdata/pci.ids": "8086  Intel Corporation\n\t9a49  Iris Xe Graphics\n\ta0f0  Wi-Fi 6 AX201\n",
	}, nil)
	if err := os.Symlink("../../usbhid", h.path(at+"1-2/1-2:1.0/driver")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../../../bus/pci/drivers/i915", h.path(pci+"0000:00:02.0/driver")); err != nil {
		t.Fatal(err)
	}
	sections, err := hardware{h}.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]Section{}
	for _, s := range sections {
		got[s.ID] = s
		for _, r := range s.Records {
			for _, v := range r.Values {
				if strings.Contains(v+r.Title, "SECRET") {
					t.Fatal("a serial number is told", r)
				}
			}
		}
	}
	c := got["computer"].Records[0].Values
	if c["model"] != "20XX (Thin Book 7)" || c["processor"] != "Fast CPU" || !strings.HasPrefix(c["cores"], "2, running") || c["memory"] != "16.0 GiB" {
		t.Fatal(c)
	}
	if r := got["graphics"].Records; len(r) != 1 || r[0].Title != "Intel Iris Xe Graphics" || r[0].Values["driver"] != "i915" {
		t.Fatal(r)
	}
	if r := got["network"].Records; len(r) != 1 || r[0].Values["driver"] != "none" {
		t.Fatal(r)
	}
	if r := got["usb"].Records; len(r) != 2 || r[0].Title != "Logi Mouse" || r[0].Values["driver"] != "usbhid" || r[1].Title != "1234:5678" {
		t.Fatal(r)
	}
	if r := got["pci"].Records; len(r) != 2 || r[1].Values["kind"] != "Wi-Fi" || r[1].Title != "Intel Wi-Fi 6 AX201" {
		t.Fatal(r)
	}
	if _, ok := got["sound"]; ok {
		t.Fatal(got)
	}
}

// The words a board's maker leaves unfilled are not shown: the mini PC said "EQi (Default string)".
func TestHardwareFiller(t *testing.T) {
	h, _ := host(t, map[string]string{
		"sys/class/dmi/id/sys_vendor": "To Be Filled By O.E.M.\n", "sys/class/dmi/id/product_name": "EQi\n",
		"sys/class/dmi/id/product_version": "Default string\n", "proc/meminfo": "MemTotal: 16777216 kB\n",
	}, nil)
	s := hardware{h}.computer()
	if v := s.Records[0].Values; v["model"] != "EQi" || v["maker"] != "" {
		t.Error(v)
	}
}
