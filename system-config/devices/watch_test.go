package devices

import "testing"

func TestParseEvent(t *testing.T) {
	msg := []byte("add@/devices/pci0000:00/usb1/1-2/host0/block/sda/sda1\x00ACTION=add\x00DEVPATH=/devices/pci0000:00/usb1/1-2/host0/block/sda/sda1\x00SUBSYSTEM=block\x00DEVNAME=sda1\x00DEVTYPE=partition\x00SEQNUM=42\x00")
	e, ok := parseEvent(msg)
	if !ok || e.Action != "add" || e.Subsystem != "block" || e.Values["DEVNAME"] != "sda1" || e.Path != "/devices/pci0000:00/usb1/1-2/host0/block/sda/sda1" {
		t.Fatal(e, ok)
	}
	if _, ok = parseEvent([]byte("libudev\x00\xfe\xed")); ok {
		t.Fatal("a udev message taken for the kernel's")
	}
}
