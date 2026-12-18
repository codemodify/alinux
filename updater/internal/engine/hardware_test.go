package engine

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestHardwareRules(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write("10-alinux.rules", "# processors\ncpu GenuineIntel intel-ucode\ncpu AuthenticAMD amd-ucode\n\npci 0403 8086 sof-firmware # sound\n")
	write("20-desktop.rules", "pci 03 8086 vulkan-intel intel-media-driver\npci 03 1002 vulkan-radeon\n")
	write("ignored.txt", "nonsense\n")
	rules, err := readHardwareRules(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(rules) != 5 {
		t.Fatalf("rules: %+v", rules)
	}
	intel := machine{CPU: "GenuineIntel", PCI: []pciID{{"030000", "8086"}, {"040300", "8086"}, {"020000", "1af4"}}}
	if got := intel.matching(rules); !slices.Equal(got, []string{"intel-ucode", "sof-firmware", "vulkan-intel", "intel-media-driver"}) {
		t.Fatalf("Intel machine: %v", got)
	}
	vm := machine{CPU: "AuthenticAMD", PCI: []pciID{{"030000", "1af4"}}}
	if got := vm.matching(rules); !slices.Equal(got, []string{"amd-ucode"}) {
		t.Fatalf("virtual machine: %v", got)
	}
	for _, bad := range []string{"cpu GenuineIntel\n", "pci 03 8086\n", "usb 1234 x\n", "cpu GenuineIntel Bad/Name\n"} {
		write("30-bad.rules", bad)
		if _, err := readHardwareRules(dir); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
}

func TestHardwarePackages(t *testing.T) {
	rules := []hardwareRule{{Kind: "cpu", Vendor: "GenuineIntel", Packages: []string{"intel-ucode"}}}
	var asked [][]string
	owner := func(known map[string]string) owners {
		return func(names []string) ([]string, []string, error) {
			asked = append(asked, names)
			var pkgs, unknown []string
			for _, n := range names {
				if p := known[n]; p != "" {
					pkgs = append(pkgs, p)
				} else {
					unknown = append(unknown, n)
				}
			}
			return pkgs, unknown, nil
		}
	}
	installed := owner(map[string]string{"i915/a.bin": "linux-firmware-intel", "i915/b.bin": "linux-firmware-intel"})
	repository := owner(map[string]string{"regulatory.db": "wireless-regdb"})
	got, err := hardwarePackages(machine{CPU: "GenuineIntel"}, rules, []string{"i915/a.bin", "i915/b.bin", "iwlwifi-old.ucode", "regulatory.db"}, installed, repository)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, []string{"intel-ucode", "linux-firmware-intel", "wireless-regdb"}) {
		t.Fatalf("packages: %v", got)
	}
	if !slices.Equal(asked[1], []string{"iwlwifi-old.ucode", "regulatory.db"}) {
		t.Fatalf("the repository was asked about %v", asked[1])
	}
}

func TestHardwareList(t *testing.T) {
	p := filepath.Join(t.TempDir(), "etc/system-update.d/hardware.txt")
	if err := writeHardwareList(p, []string{"amd-ucode", "linux-firmware-amdgpu"}); err != nil {
		t.Fatal(err)
	}
	got, err := readHardwareList(p)
	if err != nil || !slices.Equal(got, []string{"amd-ucode", "linux-firmware-amdgpu"}) {
		t.Fatalf("%v %v", got, err)
	}
	if err := os.WriteFile(p, []byte("bad name\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := readHardwareList(p); err == nil || !strings.Contains(err.Error(), "not a package name") {
		t.Fatalf("accepted a bad list: %v", err)
	}
}
