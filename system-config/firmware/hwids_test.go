package firmware

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// fwupd's own test machine (libfwupdplugin/fu-hwids-test.c): a ThinkPad T440s, and the
// hardware ids fwupd computes for it. Those that need the baseboard (03, 06, 08, 10, 13)
// it does not show the strings of, so they are left out here.
func TestHardwareIDs(t *testing.T) {
	m := Machine{
		"Manufacturer": "LENOVO", "EnclosureKind": "a", "Family": "ThinkPad T440s",
		"ProductName": "20ARS19C0C", "BiosVendor": "LENOVO", "BiosVersion": "GJET75WW (2.25 )",
		"BiosMajorRelease": "02", "BiosMinorRelease": "19",
		"ProductSku": "LENOVO_MT_20AR_BU_Think_FM_ThinkPad T440s",
	}
	ids := m.HardwareIDs()
	for _, want := range []string{
		"6de5d951-d755-576b-bd09-c5cf66b27234", // 14
		"e093d715-70f7-51f4-b6c8-b4a7e31def85", // 12
		"db73af4c-4612-50f7-b8a7-787cf4871847", // 11
		"0cf8618d-9eff-537c-9f35-46861406eb9c", // 09
		"da1da9b6-62f5-5f22-8aaa-14db7eeda2a4", // 07
		"8dc9b7c5-f5d5-5850-9ab3-bd6f0549d814", // 05
		"660ccba8-1b78-5a33-80e6-9fb8354ee873", // 04
		"f5ff077f-3eeb-5bae-be1c-e98ffe8ce5f8", // 02
		"b7cceb67-774c-537e-bf8b-22c6107e9a74", // 01
		"147efce9-f201-5fc8-ab0c-c859751c3440", // 00
	} {
		if !slices.Contains(ids, want) {
			t.Errorf("no %s in %v", want, ids)
		}
	}
}

// The same machine as Linux shows it: numbers in decimal, strings with the kernel's newline.
func TestReadMachine(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, DMI)
	os.MkdirAll(dir, 0o755)
	for name, v := range map[string]string{"sys_vendor": "LENOVO", "chassis_type": "10", "bios_release": "2.25",
		"bios_version": "GJET75WW (2.25 )  ", "product_family": "ThinkPad T440s"} {
		os.WriteFile(filepath.Join(dir, name), []byte(v+"\n"), 0o644)
	}
	m := ReadMachine(root)
	if m["EnclosureKind"] != "a" || m["BiosMajorRelease"] != "02" || m["BiosMinorRelease"] != "19" ||
		m["BiosVersion"] != "GJET75WW (2.25 )" || m["Manufacturer"] != "LENOVO" {
		t.Fatal(m)
	}
	if ids := m.HardwareIDs(); !slices.Contains(ids, "e093d715-70f7-51f4-b6c8-b4a7e31def85") {
		t.Error(ids)
	}
}
