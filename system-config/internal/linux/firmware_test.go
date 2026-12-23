package linux

import (
	"io"
	"slices"
	"testing"

	. "github.com/codemodify/alinux/system-config/settings"
)

// Firmware: the parts fwupd can update, what they run and what is new; an update is
// asked of fwupd for a part it knows, and of none other.
func TestFirmware(t *testing.T) {
	h, calls := host(t, nil, map[string]string{
		"fwupdmgr get-devices --json": `{"Devices":[
			{"Name":"System Firmware","DeviceId":"aa11","Vendor":"Maker","Version":"1.2","Flags":["internal","updatable"]},
			{"Name":"Webcam","DeviceId":"bb22","Vendor":"Other","Version":"3","Flags":["internal"]},
			{"Name":"SSD","DeviceId":"cc33","Vendor":"Disk Co","Version":"0.9","Flags":["updatable"]}]}`,
		"fwupdmgr get-updates --json": `{"Devices":[{"DeviceId":"cc33","Releases":[{"Version":"1.0","Summary":"Faster writes"}]}]}`,
	})
	p := firmware{h}
	sections, err := p.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	r := sections[0].Records
	if len(r) != 2 || r[0].Title != "System Firmware" || r[1].Title != "SSD" {
		t.Fatal(r)
	}
	if r[0].Values["update"] != "Up to date" || len(r[0].Actions) != 0 {
		t.Error(r[0])
	}
	if r[1].Values["update"] != "1.0: Faster writes" || len(r[1].Actions) != 1 || r[1].Values["version"] != "0.9" {
		t.Error(r[1])
	}
	if _, err := p.Apply(ctx, Change{Request: Request{Section: "devices", Key: "zz99", Action: "update"}, Output: io.Discard}); err == nil {
		t.Error("a part fwupd does not know")
	}
	if err := apply(t, p, Request{Section: "devices", Key: "cc33", Action: "update"}); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(*calls, "fwupdmgr update cc33 --assume-yes --no-reboot-check") {
		t.Error(*calls)
	}
}

// With nothing fwupd can update, the page says so and is no error.
func TestFirmwareNone(t *testing.T) {
	h, _ := host(t, nil, nil)
	sections, err := firmware{h}.Read(ctx)
	if err != nil || len(sections[0].Records) != 0 || sections[0].None == "" {
		t.Fatal(sections, err)
	}
}
