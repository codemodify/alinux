package devices

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// fakeDrive puts a drive with one partition into a fake machine: its folder under
// /sys/devices, the /sys/class/block links, and what udev recorded.
func fakeDrive(t *testing.T, root, at, drive string, number int, files map[string]string, udevDrive, udevPart string) {
	t.Helper()
	dir := filepath.Join(root, "sys/devices", at, "block", drive)
	part := filepath.Join(dir, drive+"1")
	all := map[string]string{
		filepath.Join(dir, "dev"):                               "8:" + itoa(number),
		filepath.Join(part, "dev"):                              "8:" + itoa(number+1),
		filepath.Join(part, "partition"):                        "1",
		filepath.Join(root, "run/udev/data/b8:"+itoa(number)):   udevDrive,
		filepath.Join(root, "run/udev/data/b8:"+itoa(number+1)): udevPart,
	}
	for name, content := range files {
		all[filepath.Join(dir, name)] = content
	}
	for name, content := range all {
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(content+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	links := filepath.Join(root, "sys/class/block")
	if err := os.MkdirAll(links, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, to := range map[string]string{drive: dir, drive + "1": part} {
		if err := os.Symlink(to, filepath.Join(links, name)); err != nil {
			t.Fatal(err)
		}
	}
}

func itoa(n int) string { return string(rune('0'+n/10)) + string(rune('0'+n%10)) }

func TestVolumes(t *testing.T) {
	root := t.TempDir()
	fakeDrive(t, root, "pci0000:00/0000:00:14.0/usb1/1-2/1-2:1.0/host6/target6:0:0/6:0:0:0", "sdb", 16,
		map[string]string{"removable": "1", "device/vendor": "SanDisk ", "device/model": "Cruzer Blade    "},
		"E:ID_SERIAL_SHORT=4C530001\nE:ID_BUS=usb", "E:ID_FS_TYPE=vfat\nE:ID_FS_UUID=1234-ABCD\nE:ID_FS_LABEL=MY_PHOTOS\nE:ID_FS_LABEL_ENC=MY\\x20PHOTOS")
	fakeDrive(t, root, "pci0000:00/0000:00:17.0/ata1/host0/target0:0:0/0:0:0:0", "sda", 0,
		map[string]string{"removable": "0", "device/vendor": "ATA", "device/model": "Big"},
		"E:ID_SERIAL_SHORT=X1\nE:ID_BUS=ata", "E:ID_FS_TYPE=ext4\nE:ID_FS_LABEL=root")
	got := Root(root).Volumes()
	if len(got) != 2 {
		t.Fatal(got)
	}
	fixed, stick := got[0], got[1]
	want := Volume{Device: "/dev/sdb1", Format: "vfat", Label: "MY PHOTOS", UUID: "1234-ABCD", Model: "Cruzer Blade", Maker: "SanDisk", Serial: "4C530001", Bus: "usb", Removable: true}
	if stick != want {
		t.Fatalf("%+v", stick)
	}
	if fixed.Removable || fixed.Bus != "ata" || fixed.Label != "root" {
		t.Fatalf("%+v", fixed)
	}
	if p := stick.Properties(); p["Kind"] != "disk" || p["Label"] != "MY PHOTOS" || p["Serial"] != "4C530001" {
		t.Fatal(p)
	}
	if _, ok := Root(root).Volume("/dev/sdz1"); ok {
		t.Fatal("a volume that is not there")
	}
}

func TestKinds(t *testing.T) {
	for _, c := range []struct{ bus, class, want string }{
		{"pci", "030000", "display"}, {"pci", "020000", "network"}, {"pci", "040300", "sound"}, {"pci", "0c0330", "usb controller"},
		{"usb", "080650", "storage"}, {"usb", "030102", "input"}, {"usb", "e00101", "bluetooth"}, {"usb", "090000", "hub"}, {"usb", "ff", ""},
	} {
		if got := (Device{Bus: c.bus, Class: c.class}).Kind(); got != c.want {
			t.Errorf("%s %s: %q", c.bus, c.class, got)
		}
	}
	p := Device{Bus: "usb", Class: "080650", Vendor: "0781", Product: "5567", Maker: "SanDisk", Name: "Cruzer Blade", Drivers: []string{"usb-storage", "uas"}}.Properties()
	if p["Kind"] != "storage" || p["Driver"] != "usb-storage uas" || p["Model"] != "Cruzer Blade" {
		t.Fatal(p)
	}
}

func TestInputs(t *testing.T) {
	root := t.TempDir()
	write := func(name, content string) {
		path := filepath.Join(root, name)
		os.MkdirAll(filepath.Dir(path), 0o755)
		os.WriteFile(path, []byte(content+"\n"), 0o644)
	}
	device := func(event, name, bus, vendor, product, key, rel, abs, props string) {
		dir := "sys/class/input/" + event + "/device/"
		write(dir+"name", name)
		write(dir+"id/bustype", bus)
		write(dir+"id/vendor", vendor)
		write(dir+"id/product", product)
		write(dir+"capabilities/key", key)
		write(dir+"capabilities/rel", rel)
		write(dir+"capabilities/abs", abs)
		write(dir+"properties", props)
	}
	// A mouse: BTN_LEFT, RIGHT, MIDDLE; REL_X, REL_Y, REL_WHEEL.
	device("event3", "Logitech USB Optical Mouse", "0003", "046d", "c077", "70000 0 0 0 0", "103", "0", "0")
	// A keyboard: keys 1 to 255 or so.
	device("event4", "AT Translated Set 2 keyboard", "0011", "0001", "0001", "fffffffffffffffe", "0", "0", "0")
	// A touchpad: BTN_TOOL_FINGER, BTN_TOUCH, BTN_LEFT; ABS_X, ABS_Y; INPUT_PROP_POINTER.
	device("event5", "SYNA Touchpad", "0018", "06cb", "cd8c", "6420 10000 0 0 0 0", "0", "3", "5")
	// A power button.
	device("event6", "Power Button", "0019", "0000", "0001", "10000000000000 0", "0", "0", "0")
	// A lid switch: no keys.
	device("event7", "Lid Switch", "0019", "0000", "0005", "0", "0", "0", "0")
	// A game controller: BTN_SOUTH to BTN_THUMBR; two sticks, the triggers and the pad.
	device("event8", "Xbox Wireless Controller", "0005", "045e", "0b13", "7fff000000000000 0 0 0 0", "0", "3003f", "0")
	got := Root(root).Inputs()
	kinds := []string{}
	for _, d := range got {
		kinds = append(kinds, d.Kind)
	}
	if want := []string{"mouse", "keyboard", "touchpad", "keys", "", "controller"}; !slices.Equal(kinds, want) {
		t.Fatal(kinds)
	}
	if p := got[0].Properties(); p["Model"] != "Logitech USB Optical Mouse" || p["Bus"] != "usb" || p["Vendor"] != "046d" || p["Event"] != "event3" {
		t.Fatal(p)
	}
	if _, ok := Root(root).Input("event99"); ok {
		t.Fatal("a device that is not there")
	}
}
