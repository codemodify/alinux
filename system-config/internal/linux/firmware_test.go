package linux

import (
	"io"
	"slices"
	"testing"

	"github.com/codemodify/alinux/system-config/firmware"
	. "github.com/codemodify/alinux/system-config/settings"
)

const fwEntry = "sys/firmware/efi/esrt/entries/entry0/"
const fwClass = "a4b51dca-8f99-4a89-9e5d-aa4e9b0a9e8a"

// Firmware: the parts in the firmware's table, what they run and how the last update went.
func TestFirmware(t *testing.T) {
	h, calls := host(t, map[string]string{
		fwEntry + "fw_class": fwClass, fwEntry + "fw_type": "1", fwEntry + "fw_version": "68",
		fwEntry + "last_attempt_version": "70", fwEntry + "last_attempt_status": "7",
	}, nil)
	p := firmwarePage{h}
	sections, err := p.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	r := sections[0].Records
	if len(r) != 1 || r[0].Values["kind"] != "The machine's firmware" || r[0].Values["version"] != "68" ||
		r[0].Values["last"] != "Failed: the battery was too low, version 70" || r[0].Values["update"] != "Not looked for yet" || len(r[0].Actions) != 0 {
		t.Fatal(r)
	}
	if err := apply(t, p, Request{Section: "devices", Action: "refresh"}); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(*calls, "system-firmware check") {
		t.Error(*calls)
	}
	// Looked, and the service knows nothing of the part: its maker publishes no updates there.
	looked := firmware.Found{}.At.AddDate(2026, 0, 0)
	if err := firmware.SaveFound(h.path("/"), firmware.Found{At: looked}); err != nil {
		t.Fatal(err)
	}
	sections, _ = p.Read(ctx)
	if u := sections[0].Records[0].Values["update"]; u != "None: its maker publishes no updates on the service" {
		t.Error(u)
	}
	// Known, with nothing newer: up to date, under the name the service gives it.
	if err := firmware.SaveFound(h.path("/"), firmware.Found{At: looked, Known: map[string]string{fwClass: "Board"}}); err != nil {
		t.Fatal(err)
	}
	sections, _ = p.Read(ctx)
	if r := sections[0].Records[0]; r.Title != "Board" || r.Values["update"] != "Up to date" {
		t.Error(r)
	}
	// What system-firmware check found: an update, offered and installed through it.
	if err := firmware.SaveFound(h.path("/"), firmware.Found{At: firmware.Found{}.At.AddDate(2026, 0, 0),
		Updates: map[string]firmware.Release{fwClass: {Name: "Board", Text: "0.0.72", Format: firmware.Triplet, Summary: "Safer"}}}); err != nil {
		t.Fatal(err)
	}
	sections, _ = p.Read(ctx)
	r = sections[0].Records
	if r[0].Title != "Board" || r[0].Values["update"] != "0.0.72: Safer" || r[0].Values["version"] != "0.0.68" || len(r[0].Actions) != 1 {
		t.Fatal(r)
	}
	if err := apply(t, p, Request{Section: "devices", Key: fwClass, Action: "update"}); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(*calls, "system-firmware update "+fwClass) {
		t.Error(*calls)
	}
	if _, err := p.Apply(ctx, Change{Request: Request{Section: "devices", Key: "1f9b42a0-2d2e-4c39-a3e4-5b8c8d3b9e11", Action: "update"}, Output: io.Discard}); err == nil {
		t.Error("a part with no update found")
	}
}

// With no table, the page says so and is no error.
func TestFirmwareNone(t *testing.T) {
	h, _ := host(t, nil, nil)
	sections, err := firmwarePage{h}.Read(ctx)
	if err != nil || len(sections[0].Records) != 0 || sections[0].None == "" {
		t.Fatal(sections, err)
	}
}
