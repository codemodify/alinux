package linux

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	. "github.com/codemodify/alinux/system-config/settings"
)

func TestOwnDevices(t *testing.T) {
	mouse := "sys/class/input/event3/device/"
	h, calls := host(t, map[string]string{
		mouse + "name": "Logitech USB Optical Mouse", mouse + "id/bustype": "0003", mouse + "id/vendor": "046d", mouse + "id/product": "c077",
		mouse + "capabilities/key": "70000 0 0 0 0", mouse + "capabilities/rel": "103", mouse + "capabilities/abs": "0", mouse + "properties": "0",
	}, map[string]string{"pw-dump --no-colors": `[{"id":30,"type":"PipeWire:Interface:Device","info":{"props":{"device.bus":"usb","device.product.name":"Headset"}}},
		{"id":31,"type":"PipeWire:Interface:Node","info":{"props":{"media.class":"Audio/Sink","node.name":"alsa_output.usb-headset","device.id":30}}}]`})
	d := &fakeDesktop{in: input{}}
	p := ownDevices{h: h, d: d, dir: t.TempDir()}
	// A file of the person's own, written by hand, in other words.
	check(t, os.WriteFile(filepath.Join(p.dir, "10-mine.device"), []byte("[Match]\nKind=mouse\n[Device]\nLeftHanded=true\n"), 0o644))

	sections, err := p.Read(ctx)
	if err != nil || len(sections) != 1 || sections[0].ID != "sound" { // mice are among the peripherals now
		t.Fatal(sections, err)
	}
	s := sections[0].Records[0]
	if s.Key != "speakers-alsa-output-usb-headset" || s.Title != "Headset (speakers)" {
		t.Fatal(s)
	}
	if err := apply(t, p, Request{Section: "sound", Key: s.Key, Values: Values{"default": "yes", "volume": "40", "mute": ""}}); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(*calls, "wpctl set-default 31") || !slices.Contains(*calls, "wpctl set-volume 31 40%") {
		t.Fatal(*calls)
	}
	// Everything back to as for all: the file goes.
	if err := apply(t, p, Request{Section: "sound", Key: s.Key, Values: Values{"default": "", "volume": "", "mute": ""}}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(p.dir, s.Key+".device")); !os.IsNotExist(err) {
		t.Fatal("a file that does nothing stayed")
	}
	if err := apply(t, p, Request{Section: "sound", Key: "speakers-gone", Values: Values{"default": "yes"}}); err == nil || !strings.Contains(err.Error(), "not here") {
		t.Fatal(err)
	}
}

func TestFileName(t *testing.T) {
	for in, want := range map[[2]string]string{{"mouse", "Logitech USB  Mouse"}: "mouse-logitech-usb-mouse", {"disk", "1234-ABCD"}: "disk-1234-abcd", {"speakers", "../x"}: "speakers-x"} {
		if got := fileName(in[0], in[1]); got != want {
			t.Errorf("%v: %q", in, got)
		}
	}
}
