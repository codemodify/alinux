package linux

import (
	"testing"
)

// Firmware: the parts in the firmware's table, what they run and how the last update went.
func TestFirmware(t *testing.T) {
	const e = "sys/firmware/efi/esrt/entries/entry0/"
	h, _ := host(t, map[string]string{
		e + "fw_class": "a4b51dca-8f99-4a89-9e5d-aa4e9b0a9e8a", e + "fw_type": "1", e + "fw_version": "68",
		e + "last_attempt_version": "70", e + "last_attempt_status": "7",
	}, nil)
	sections, err := firmwarePage{h}.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	r := sections[0].Records
	if len(r) != 1 || r[0].Values["kind"] != "The machine's firmware" || r[0].Values["version"] != "68" ||
		r[0].Values["last"] != "Failed: the battery was too low, version 70" {
		t.Fatal(r)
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
