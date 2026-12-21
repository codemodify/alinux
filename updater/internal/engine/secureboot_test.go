package engine

import (
	"strings"
	"testing"
	"time"
)

func TestEntryStartsOneImage(t *testing.T) {
	d := Deployment{ID: "g1", Core: "g1", PartUUID: "p1", Name: "clinux", BootHashes: map[string]string{ukiName: "c"}}
	entry := entryText(d)
	if !strings.Contains(entry, "\nefi /system/g1/system.efi\n") || strings.Contains(entry, "linux /") || strings.Contains(entry, "initrd") {
		t.Fatal(entry)
	}
	// Secure Boot starts the image with its own command line: it must be the entry's.
	options := "options " + kernelOptions(d) + "\n"
	if !strings.HasSuffix(entry, options) || !strings.Contains(options, "system.state=g1 ") {
		t.Fatal(entry)
	}
}

func TestEntryTitleIsADate(t *testing.T) {
	d := Deployment{ID: "20261221T064035-177df244d2c6a9b0", Core: "x", Name: "blinux", Created: time.Date(2026, 12, 21, 6, 40, 35, 0, time.Local)}
	if entry := entryText(d); !strings.HasPrefix(entry, "title blinux, 21 Dec 2026 06:40\n") {
		t.Fatal(entry)
	}
}

func TestNoKeysNoSignedImage(t *testing.T) {
	if withSecureBoot(t.TempDir()) {
		t.Fatal("an empty folder has keys")
	}
}
