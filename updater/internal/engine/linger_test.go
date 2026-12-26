package engine

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLingerWithTerminal(t *testing.T) {
	root := t.TempDir()
	if err := lingerWithTerminal(root, "ann"); err != nil || exists(filepath.Join(root, "var/lib/systemd/linger/ann")) {
		t.Fatalf("without the Terminal's daemon: %v, or the user lingers", err)
	}
	if err := os.MkdirAll(filepath.Join(root, "usr/bin"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, terminalDaemon), nil, 0755); err != nil {
		t.Fatal(err)
	}
	if err := lingerWithTerminal(root, "ann"); err != nil || !exists(filepath.Join(root, "var/lib/systemd/linger/ann")) {
		t.Fatalf("with the Terminal's daemon: %v, or the user does not linger", err)
	}
}
