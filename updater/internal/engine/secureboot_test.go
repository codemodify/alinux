package engine

import (
	"strings"
	"testing"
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

func TestNoKeysNoSignedImage(t *testing.T) {
	if withSecureBoot(t.TempDir()) {
		t.Fatal("an empty folder has keys")
	}
}
