package engine

import (
	"strings"
	"testing"
)

func TestSignedEntry(t *testing.T) {
	d := Deployment{ID: "g1", Core: "g1", PartUUID: "p1", Name: "CodaLinux", BootHashes: map[string]string{"vmlinuz-linux": "a", "initramfs-linux.img": "b"}}
	plain := entryText(d)
	if !strings.Contains(plain, "\nlinux /system/g1/vmlinuz-linux\ninitrd /system/g1/initramfs-linux.img\n") || strings.Contains(plain, "efi ") {
		t.Fatal(plain)
	}
	d.BootHashes[ukiName] = "c"
	signed := entryText(d)
	if !strings.Contains(signed, "\nefi /system/g1/system.efi\n") || strings.Contains(signed, "linux /") {
		t.Fatal(signed)
	}
	// Secure Boot starts the image with its own command line: it must be the entry's.
	options := "options " + kernelOptions(d) + "\n"
	if !strings.HasSuffix(plain, options) || !strings.HasSuffix(signed, options) || !strings.Contains(options, "system.state=g1 ") {
		t.Fatal(plain, signed)
	}
}

func TestNoKeysNoSignedImage(t *testing.T) {
	if withSecureBoot(t.TempDir()) {
		t.Fatal("an empty folder has keys")
	}
}
