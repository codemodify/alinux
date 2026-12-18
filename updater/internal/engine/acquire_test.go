package engine

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOfflineAcquisitionUsesOnlyEmbeddedSignedArtifacts(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "iso")
	packages := filepath.Join(source, "packages")
	if err := os.MkdirAll(packages, 0755); err != nil {
		t.Fatal(err)
	}
	hashes := map[string]string{}
	for n := 1; n <= 5; n++ {
		name := fmt.Sprintf("fixture%d-1-1-x86_64.pkg.tar.zst", n)
		content := []byte(fmt.Sprintf("signed package %d", n))
		if err := os.WriteFile(filepath.Join(packages, name), content, 0644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(packages, name+".sig"), []byte("detached signature"), 0644); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(content)
		hashes[name] = hex.EncodeToString(sum[:])
	}
	if err := writeJSON(filepath.Join(source, "archives.json"), hashes); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "repositories.json"), []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var urls strings.Builder
	for name := range hashes {
		urls.WriteString("https://mirror.example/core/os/x86_64/" + name + "\n")
	}
	if err := os.WriteFile(filepath.Join(source, "package-urls.txt"), []byte(urls.String()), 0600); err != nil {
		t.Fatal(err)
	}
	// A machine that keeps two of the five records only those two.
	keep := map[string]bool{"fixture1-1-1-x86_64.pkg.tar.zst": true, "fixture3-1-1-x86_64.pkg.tar.zst": true}
	some := filepath.Join(dir, "some-work")
	if archives, err := acquireOffline(some, filepath.Join(dir, "some-cache"), source, keep); err != nil || len(archives) != 2 {
		t.Fatalf("kept %d archives (%v), want 2", len(archives), err)
	}
	var recorded map[string]string
	if err := readJSON(filepath.Join(some, "archives.json"), &recorded); err != nil || len(recorded) != 2 || recorded["fixture3-1-1-x86_64.pkg.tar.zst"] == "" {
		t.Fatalf("the record names other packages than those kept: %v %v", recorded, err)
	}
	plan, err := os.ReadFile(filepath.Join(some, "package-urls.txt"))
	if err != nil || strings.Count(string(plan), "\n") != 2 || strings.Contains(string(plan), "fixture2") {
		t.Fatalf("the plan names other packages than those kept: %q %v", plan, err)
	}
	cache := filepath.Join(dir, "data/cache")
	archives, err := acquireOffline(filepath.Join(dir, "work"), cache, source, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(archives) != len(hashes) {
		t.Fatalf("copied %d archives, want %d", len(archives), len(hashes))
	}
	for _, archive := range archives {
		if !strings.HasPrefix(archive, cache+string(os.PathSeparator)) || !exists(archive+".sig") {
			t.Fatalf("archive was not copied with its signature to data: %s", archive)
		}
	}
	first := filepath.Base(archives[0])
	if err := os.WriteFile(filepath.Join(packages, first), []byte("corrupt"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := acquireOffline(filepath.Join(dir, "corrupt-work"), filepath.Join(dir, "corrupt-cache"), source, nil); err == nil || !strings.Contains(err.Error(), "hash mismatch") {
		t.Fatalf("corrupt embedded package was accepted: %v", err)
	}
}

func TestAcquisitionRetriesFrozenPlanAndIgnoresUnrelatedCache(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	cache := filepath.Join(dir, "cache")
	for _, p := range []string{bin, cache} {
		if err := os.MkdirAll(p, 0755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("ALINUX_PACKAGE_CACHE", cache)
	t.Setenv("ALINUX_ACQUIRE_TRACE", filepath.Join(dir, "trace"))
	t.Setenv("ALINUX_ACQUIRE_COUNT", filepath.Join(dir, "count"))
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	script := `#!/bin/sh
set -eu
printf '%s\n' "$*" >> "$ALINUX_ACQUIRE_TRACE"
db=""
mode=""
while [ "$#" -gt 0 ]; do
 case "$1" in --dbpath) db="$2"; shift;; -Sy|-Sp|-Sw) mode="$1";; esac
 shift
done
case "$mode" in
 -Sy) mkdir -p "$db/sync"; printf 'fixed-index' > "$db/sync/core.db";;
 -Sp) for n in 1 2 3 4 5; do printf 'https://mirror.example/pkg%s-1-1-x86_64.pkg.tar.zst\n' "$n"; done;;
 -Sw)
  count=0; [ ! -f "$ALINUX_ACQUIRE_COUNT" ] || count=$(cat "$ALINUX_ACQUIRE_COUNT")
  count=$((count+1)); printf '%s' "$count" > "$ALINUX_ACQUIRE_COUNT"
  [ "$count" -ge 3 ] || exit 42
  for n in 1 2 3 4 5; do printf 'authenticated-fixture' > "$ALINUX_PACKAGE_CACHE/pkg$n-1-1-x86_64.pkg.tar.zst"; printf 'fixture-signature' > "$ALINUX_PACKAGE_CACHE/pkg$n-1-1-x86_64.pkg.tar.zst.sig"; done
 ;;
 *) exit 99;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "pacman"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cache, "obsolete-9-1-x86_64.pkg.tar.zst"), []byte("unrelated"), 0644); err != nil {
		t.Fatal(err)
	}
	archives, err := acquirePackages(filepath.Join(dir, "operation"), []string{"pkg1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(archives) != 5 {
		t.Fatalf("selected %d archives; unrelated cache entered plan", len(archives))
	}
	trace, err := os.ReadFile(filepath.Join(dir, "trace"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(trace)
	if strings.Count(text, " -Sy\n") != 1 || strings.Count(text, " -Sw pkg1\n") != 3 {
		t.Fatalf("metadata was refreshed during retry or retry count incorrect:\n%s", text)
	}
}

func TestRepositoryMetadataResolverFailureIsConcise(t *testing.T) {
	dir := t.TempDir()
	pacman := filepath.Join(dir, "pacman")
	script := `#!/bin/sh
for n in 1 2 3 4 5 6 7 8 9 10; do
  printf "error: failed retrieving core.db from mirror%s.example: Could not resolve host: mirror%s.example\n" "$n" "$n" >&2
done
exit 1
`
	if err := os.WriteFile(pacman, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	err := syncRepositoryMetadata([]string{"-Sy"})
	if err == nil {
		t.Fatal("resolver failure was accepted")
	}
	got := err.Error()
	if !strings.Contains(got, "network name resolution is unavailable") {
		t.Fatalf("missing actionable resolver diagnosis: %q", got)
	}
	if strings.Contains(got, "mirror1.example") || strings.Count(got, "\n") > 1 {
		t.Fatalf("per-mirror failure transcript escaped: %q", got)
	}
}

func TestRepositoryMetadataSyncTriesAgainAfterADroppedConnection(t *testing.T) {
	dir := t.TempDir()
	count := filepath.Join(dir, "count")
	// The first sync fails as a mirror that resets the stream; the second works.
	script := `#!/bin/sh
echo x >>"` + count + `"
[ "$(wc -l <"` + count + `")" -ge 2 ] && exit 0
echo "error: failed retrieving file 'extra.db' from mirror.example : HTTP/2 stream 1 reset by server" >&2
exit 1
`
	if err := os.WriteFile(filepath.Join(dir, "pacman"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	wait := syncRetryWait
	syncRetryWait = 0
	t.Cleanup(func() { syncRetryWait = wait })
	if err := syncRepositoryMetadata([]string{"-Sy"}); err != nil {
		t.Fatalf("one dropped connection ended the sync: %v", err)
	}
	if data, _ := os.ReadFile(count); strings.Count(string(data), "x") != 2 {
		t.Fatalf("pacman ran %d times, want 2", strings.Count(string(data), "x"))
	}
}
