package engine

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestCopyFilePreservesSymbolicLink(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "libexample.so.1.0")
	link := filepath.Join(dir, "libexample.so.1")
	if err := os.WriteFile(real, []byte("library"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Base(real), link); err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(dir, "candidate", filepath.Base(link))
	if err := copyFile(link, destination); err != nil {
		t.Fatal(err)
	}
	target, err := os.Readlink(destination)
	if err != nil {
		t.Fatalf("copied payload link became a regular file: %v", err)
	}
	if target != filepath.Base(real) {
		t.Fatalf("copied link target = %q, want %q", target, filepath.Base(real))
	}
}

// An update that finds nothing newer leaves the system up to date, not failed.
func TestRecordResult(t *testing.T) {
	op := &Operation{Phase: "preparing", Error: "old"}
	recordResult(op, fmt.Errorf("%w: this system already has the latest packages", errNothingNew))
	if op.Phase != upToDate || op.Error != "" {
		t.Fatal(op)
	}
	op = &Operation{Phase: "writing inactive core"}
	recordResult(op, errors.New("disk full"))
	if op.Phase != "failed" || op.Error != "disk full" {
		t.Fatal(op)
	}
	op = &Operation{Phase: "publishing"}
	recordResult(op, errors.New("power"))
	if op.Phase != "publishing" || op.Error != "power" {
		t.Fatal("an interrupted publication must stay for reconciliation:", op)
	}
}
