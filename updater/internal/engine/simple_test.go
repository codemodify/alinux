package engine

import (
	"strings"
	"testing"
)

func TestLayouts(t *testing.T) {
	for _, c := range []struct {
		d    Distro
		two  bool
		disk int64
	}{
		{Distro{ID: "alinux"}, false, 512<<20 + 8<<30},
		{Distro{ID: "blinux", Parent: "alinux"}, true, 0},
		{Distro{ID: "clinux", Parent: "blinux"}, true, 0},
		{Distro{ID: "server", Parent: "alinux"}, false, 512<<20 + 8<<30},
	} {
		c.d.Disk.SystemGiB = 4
		if c.d.twoCopies() != c.two || !c.two && c.d.simpleMinimum() != c.disk {
			t.Errorf("%s: two copies %v, minimum %d", c.d.ID, c.d.twoCopies(), c.d.simpleMinimum())
		}
	}
}

func TestOwnRepositoryFirst(t *testing.T) {
	conf := "[options]\nHoldPkg = pacman\n\n[core]\nInclude = /etc/pacman.d/mirrorlist\n\n[extra]\nInclude = /etc/pacman.d/mirrorlist\n"
	got := withOwnRepository(conf, "file:///system-data/repository")
	if strings.Index(got, "[system]") > strings.Index(got, "[core]") || !strings.Contains(got, "Server = file:///system-data/repository\n") {
		t.Fatal(got)
	}
	if withOwnRepository(got, "x") != got {
		t.Fatal("added twice")
	}
}
