package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func script(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestRunsEachOnceAndRetriesFailures(t *testing.T) {
	dir, state := t.TempDir(), t.TempDir()
	done, log := filepath.Join(state, "done"), filepath.Join(state, "log")
	script(t, dir, "10-first", "echo first >>"+log)
	script(t, dir, "20-offline", "test -e "+filepath.Join(state, "online")+" && echo offline >>"+log)
	script(t, dir, "30-last", "echo last >>"+log)
	if err := run(dir, done); err == nil || !strings.Contains(err.Error(), "20-offline") {
		t.Fatal("a failing script must be reported:", err)
	}
	if err := os.WriteFile(filepath.Join(state, "online"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := run(dir, done); err != nil {
		t.Fatal(err)
	}
	if err := run(dir, done); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(log)
	if string(got) != "first\nlast\noffline\n" {
		t.Fatalf("each script runs until it succeeds, then never again: %q", got)
	}
	names, _ := os.ReadFile(done)
	if string(names) != "10-first\n30-last\n20-offline\n" {
		t.Fatalf("%q", names)
	}
}

func TestNoFolder(t *testing.T) {
	if err := run(filepath.Join(t.TempDir(), "none"), filepath.Join(t.TempDir(), "done")); err != nil {
		t.Fatal(err)
	}
}
