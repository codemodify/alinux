package linux

import (
	"slices"
	"testing"

	. "github.com/codemodify/alinux/system-config/settings"
)

// Backup: none at first, set up on a folder that is there; then the snapshots, newest
// first, each restored into a folder through system-backup.
func TestBackups(t *testing.T) {
	h, calls := host(t, map[string]string{"/run/media/a/Drive/x": ""}, map[string]string{
		"system-backup list --json": `[{"Name":"2026-12-22T100000Z","Time":"2026-12-22T10:00:00Z","Files":10,"Bytes":2048},
			{"Name":"2026-12-23T100000Z","Time":"2026-12-23T10:00:00Z","Files":12,"Bytes":4096}]`,
	})
	p := backups{h: h, config: "/home/a/.config", home: "/home/a"}
	sections, _ := p.Read(ctx)
	if len(sections) != 1 || sections[0].Records[0].Values["to"] != "Nowhere yet" {
		t.Fatal(sections)
	}
	if err := apply(t, p, Request{Section: "place", Action: "setup", Values: Values{"folder": "/run/media/a/Gone"}}); err == nil {
		t.Error("a folder that is not there")
	}
	if err := apply(t, p, Request{Section: "place", Action: "setup", Values: Values{"folder": "/run/media/a/Drive"}}); err != nil {
		t.Fatal(err)
	}
	h.write("/home/a/.config/system-backup/config.json", `{"to":"/run/media/a/Drive"}`, 0o600)
	sections, _ = p.Read(ctx)
	if len(sections) != 2 || sections[1].Records[0].Key != "2026-12-23T100000Z" || sections[1].Records[0].Values["files"] != "12 files, 4 kB" {
		t.Fatal(sections)
	}
	if err := apply(t, p, Request{Section: "snapshots", Key: "2026-12-22T100000Z", Action: "restore", Values: Values{"into": "/home/a/Restored", "path": "/home/a/Documents"}}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"system-backup init --to /run/media/a/Drive", "system-backup restore 2026-12-22T100000Z --into /home/a/Restored --path /home/a/Documents"} {
		if !slices.Contains(*calls, want) {
			t.Error("not asked:", want, *calls)
		}
	}
}
