package engine

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestHardwarePackages(t *testing.T) {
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
	got, err := hardwarePackages(found{Packages: []string{"intel-ucode"}, Firmware: []string{"i915/a.bin", "i915/b.bin", "iwlwifi-old.ucode", "regulatory.db"}}, installed, repository)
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
