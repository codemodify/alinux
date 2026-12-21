package engine

import (
	"bytes"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestLayerParts(t *testing.T) {
	needs := map[string][]string{
		"alinux": {"glibc", "linux", "alinux"},
		"blinux": {"bubblewrap", "go", "blinux"},
		"clinux": {"mesa", "clinux", "glibc"},
		"intel":  {"intel-ucode"},
	}
	resolve := func(seeds []string) ([]string, error) {
		var all []string
		for _, s := range seeds {
			for _, n := range needs[s] {
				if !slices.Contains(all, n) {
					all = append(all, n)
				}
			}
		}
		return all, nil
	}
	d := Distro{ID: "clinux", Name: "clinux", Parent: "blinux", Summary: "Desktop"}
	parts, owner, err := layerParts(d, resolve, []string{"intel"})
	if err != nil {
		t.Fatal(err)
	}
	want := []progressPart{
		{"alinux", "Base system (alinux)", 3},
		{"blinux", "Safe updates and sandboxes (blinux)", 3},
		{"clinux", "Desktop (clinux)", 2},
		{"drivers", "Drivers for this machine", 1},
	}
	if !reflect.DeepEqual(parts, want) {
		t.Fatalf("parts %+v", parts)
	}
	if owner["glibc"] != "alinux" || owner["mesa"] != "clinux" || owner["intel-ucode"] != "drivers" {
		t.Fatal(owner)
	}
	// alinux alone, without drivers found.
	parts, _, _ = layerParts(Distro{ID: "alinux", Name: "alinux"}, resolve, nil)
	if len(parts) != 1 || parts[0].ID != "alinux" {
		t.Fatal(parts)
	}
}

func TestArchiveName(t *testing.T) {
	for in, want := range map[string]string{
		"/c/linux-api-headers-6.18-1-x86_64.pkg.tar.zst": "linux-api-headers",
		"glibc-2.42+r3-1-x86_64.pkg.tar.zst":             "glibc",
		"lib32-x-1:2.0-3-any.pkg.tar.zst":                "lib32-x",
	} {
		if got := archiveName(in); got != want {
			t.Errorf("archiveName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPacmanWatch(t *testing.T) {
	var events, log bytes.Buffer
	r := progress
	defer func() { progress = r }()
	progress = &reporter{w: &events}
	progress.parts([]progressPart{{"alinux", "Base", 2}}, map[string]string{"glibc": "alinux", "bash": "alinux"})
	w := &pacmanWatch{w: &log}
	w.Write([]byte(":: Processing package changes...\ninstalling gl"))
	w.Write([]byte("ibc...\ninstalling bash...\nOptional\n"))
	if !strings.Contains(log.String(), "installing glibc...") {
		t.Fatal("the log lost pacman's output")
	}
	var got []progressEvent
	for _, line := range strings.Split(strings.TrimSpace(events.String()), "\n") {
		var e progressEvent
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatal(err)
		}
		got = append(got, e)
	}
	if len(got) != 3 || got[1].Item != "glibc" || got[2].Done != 2 || got[2].Total != 2 || got[2].Part != "alinux" {
		t.Fatalf("%+v", got)
	}
}
