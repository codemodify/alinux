package devices

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func file(t *testing.T, root, name, text string) {
	t.Helper()
	path := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func link(t *testing.T, root, name, to string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(filepath.Join(root, name)), 0o755)
	if err := os.Symlink(to, filepath.Join(root, name)); err != nil {
		t.Fatal(err)
	}
}

// fake is a machine with an Intel graphics card, a USB network adapter and a hub.
func fake(t *testing.T) Root {
	root := t.TempDir()
	file(t, root, "proc/cpuinfo", "processor\t: 0\nvendor_id\t: GenuineIntel\nmodel name\t: Intel(R) Core(TM) i5\n\nprocessor\t: 1\nvendor_id\t: GenuineIntel\n")
	file(t, root, "proc/modules", "i915 4096 0 - Live 0x0\nax88179_178a 16 0 - Live 0x0\n")
	gpu := "sys/bus/pci/devices/0000:00:02.0/"
	file(t, root, gpu+"class", "0x030000\n")
	file(t, root, gpu+"vendor", "0x8086\n")
	file(t, root, gpu+"device", "0x46a6\n")
	link(t, root, gpu+"driver", "../../../bus/pci/drivers/i915")
	net := "sys/bus/usb/devices/1-2/"
	file(t, root, net+"idVendor", "0b95\n")
	file(t, root, net+"idProduct", "1790\n")
	file(t, root, net+"bDeviceClass", "00\n")
	file(t, root, net+"bDeviceSubClass", "00\n")
	file(t, root, net+"bDeviceProtocol", "00\n")
	file(t, root, net+"serial", "0000249B\n")
	file(t, root, net+"1-2:1.0/bInterfaceClass", "ff\n")
	file(t, root, net+"1-2:1.0/bInterfaceSubClass", "ff\n")
	file(t, root, net+"1-2:1.0/bInterfaceProtocol", "00\n")
	link(t, root, net+"1-2:1.0/driver", "../../../../bus/usb/drivers/ax88179_178a")
	link(t, root, "sys/bus/usb/devices/1-2:1.0", "1-2/1-2:1.0")
	hub := "sys/bus/usb/devices/usb1/"
	file(t, root, hub+"idVendor", "1d6b\n")
	file(t, root, hub+"idProduct", "0002\n")
	file(t, root, hub+"bDeviceClass", "09\n")
	file(t, root, hub+"product", "xHCI Host Controller\n")
	file(t, root, "usr/share/hwdata/pci.ids", "# list\n8086  Intel Corporation\n\t46a6  Alder Lake-P GT2 [Iris Xe Graphics]\n\t\t1028 0b19  a subsystem\n\nC 00  Unclassified device\n")
	file(t, root, "usr/share/hwdata/usb.ids", "0b95  ASIX Electronics Corp.\n\t1790  AX88179 Gigabit Ethernet\n1d6b  Linux Foundation\n")
	return Root(root)
}

func TestRead(t *testing.T) {
	m, err := fake(t).Read()
	if err != nil {
		t.Fatal(err)
	}
	if m.CPU != "GenuineIntel" || m.CPUModel != "Intel(R) Core(TM) i5" || !slices.Equal(m.Modules, []string{"ax88179_178a", "i915"}) {
		t.Fatal(m)
	}
	if len(m.Devices) != 3 {
		t.Fatalf("%+v", m.Devices)
	}
	gpu, net, hub := m.Devices[0], m.Devices[1], m.Devices[2]
	if gpu.Bus != "pci" || gpu.Class != "030000" || gpu.Vendor != "8086" || gpu.Maker != "Intel" || gpu.Name != "Alder Lake-P GT2 [Iris Xe Graphics]" || !slices.Equal(gpu.Drivers, []string{"i915"}) {
		t.Fatalf("%+v", gpu)
	}
	if net.Slot != "1-2" || net.Class != "ffff00" || net.Maker != "ASIX Electronics" || net.Name != "AX88179 Gigabit Ethernet" ||
		!slices.Equal(net.Drivers, []string{"ax88179_178a"}) || net.Serial != "0000249B" || net.Hub() {
		t.Fatalf("%+v", net)
	}
	if !hub.Hub() || hub.Name != "xHCI Host Controller" || hub.Maker != "Linux Foundation" {
		t.Fatalf("%+v", hub)
	}
}

func TestRules(t *testing.T) {
	m, err := fake(t).Read()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	file(t, dir, "10-base.rules", "# comment\ncpu GenuineIntel intel-ucode\ncpu AuthenticAMD amd-ucode\npci 0401 8086 sof-firmware\n")
	file(t, dir, "20-desktop.rules", "pci 03 8086 vulkan-intel intel-media-driver # Intel graphics\npci 03 1002 vulkan-radeon\npci 03 8086:4600-46ff intel-range\npci 03 8086:4700-ffff not-range\nusb 0b95:1790 asix-extra\nusb 0b95 asix-all\nusb 0b95:0001 not-this\n")
	file(t, dir, "notes.txt", "not a rules file")
	rules, err := ReadRules(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := m.Packages(rules); !slices.Equal(got, []string{"asix-all", "asix-extra", "intel-media-driver", "intel-range", "intel-ucode", "vulkan-intel"}) {
		t.Fatal(got)
	}
	if got := AllPackages(rules); len(got) != 11 {
		t.Fatal(got)
	}
	for _, bad := range []string{"pci 03 x8086 p", "pci 03 10de:1e00 p", "pci 03 10de:1e00-ff p", "pci 03 10de:2000-1e00 p", "usb 0b95:zz p", "pci 03 8086 Not/A/Package", "disk sda p", "cpu GenuineIntel"} {
		file(t, dir, "30-bad.rules", bad+"\n")
		if _, err := ReadRules(dir); err == nil {
			t.Error("taken:", bad)
		}
	}
}
