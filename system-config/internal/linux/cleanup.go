package linux

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"

	. "github.com/codemodify/alinux/system-config/settings"
)

// cleanup is what can go to make room on the disk: the machine's leftovers, and the
// person's own (space). Each says how much room it takes, and goes only when asked.
type cleanup struct{ h *Host }

func (cleanup) About() Area {
	return Area{ID: "cleanup", Title: "Clean-up", Help: "What can go to make room on the disk"}
}

// leftover is something that can be cleaned, and how.
type leftover struct {
	key, title, help string
	folder           string   // under the root: what it holds is what cleaning removes
	clean            []string // a command that cleans in the place of removing
}

var leftovers = []leftover{
	{key: "packages", title: "Downloaded packages", help: "Kept after they were installed; updates bring their own", folder: "var/cache/pacman/pkg"},
	{key: "journal", title: "Old logs", help: "All but the last 100 MB of the journal", folder: "var/log/journal",
		clean: []string{"journalctl", "--vacuum-size=100M"}},
	{key: "crashes", title: "Crash reports", help: "What programs that crashed left, for finding why", folder: "var/lib/systemd/coredump"},
}

func (p cleanup) Read(context.Context) ([]Section, error) {
	s := Section{ID: "machine", Title: "Clean-up", Help: "What can go to make room on the disk", List: true,
		Fields: []Field{{ID: "size", Title: "Takes", Kind: Text, ReadOnly: true}}}
	for _, l := range leftovers {
		n := folderSize(p.h.path(l.folder))
		r := Record{Key: l.key, Title: l.title, Values: Values{"size": size(n)}}
		if n > 0 {
			r.Actions = []Action{{ID: "clean", Title: "Clean", Help: l.help, Confirm: "Clean " + l.title + "? This can not be undone."}}
		}
		s.Records = append(s.Records, r)
	}
	return []Section{s}, nil
}

func (p cleanup) Apply(ctx context.Context, c Change) (*Request, error) {
	for _, l := range leftovers {
		if l.key != c.Key || c.Action != "clean" {
			continue
		}
		if l.clean != nil {
			return nil, p.h.Stream(ctx, c.Output, l.clean[0], l.clean[1:]...)
		}
		return nil, empty(p.h.path(l.folder))
	}
	return nil, wrongRequest(c)
}

// folderSize is the room what a folder holds takes, in bytes.
func folderSize(dir string) int64 {
	var n int64
	filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if info, err := d.Info(); err == nil {
				n += info.Size()
			}
		}
		return nil
	})
	return n
}

// empty removes what a folder holds, leaving the folder.
func empty(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	for _, e := range entries {
		if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
			return err
		}
	}
	return nil
}

// space is the person's own leftovers: their Trash and the small pictures of files.
type space struct {
	h    *Host
	data string // XDG_DATA_HOME
	home string
}

func (space) About() Area {
	return Area{ID: "space", Title: "Your clean-up", Help: "What of yours can go to make room"}
}

func (p space) folders() []leftover {
	return []leftover{
		{key: "trash", title: "Trash", help: "What you deleted, for good", folder: filepath.Join(p.data, "Trash")},
		{key: "thumbnails", title: "Small pictures of files", help: "Made again when they are shown", folder: filepath.Join(p.home, ".cache", "thumbnails")},
	}
}

func (p space) Read(context.Context) ([]Section, error) {
	s := Section{ID: "yours", Title: "Your clean-up", List: true,
		Fields: []Field{{ID: "size", Title: "Takes", Kind: Text, ReadOnly: true}}}
	for _, l := range p.folders() {
		n := folderSize(p.h.path(l.folder))
		r := Record{Key: l.key, Title: l.title, Values: Values{"size": size(n)}}
		if n > 0 {
			clean := Action{ID: "clean", Title: "Clean", Help: l.help, Confirm: "Remove the small pictures? They are made again."}
			if l.key == "trash" {
				clean.Title, clean.Confirm = "Empty", "Empty the Trash? What is in it is gone for good."
			}
			r.Actions = []Action{clean}
		}
		s.Records = append(s.Records, r)
	}
	return []Section{s}, nil
}

func (p space) Apply(_ context.Context, c Change) (*Request, error) {
	for _, l := range p.folders() {
		if l.key == c.Key && c.Action == "clean" {
			if l.key == "trash" { // the Trash's own folders stay, as the spec has them
				for _, part := range []string{"files", "info", "expunged"} {
					if err := empty(p.h.path(filepath.Join(l.folder, part))); err != nil {
						return nil, err
					}
				}
				os.Remove(p.h.path(filepath.Join(l.folder, "directorysizes")))
				return nil, nil
			}
			return nil, empty(p.h.path(l.folder))
		}
	}
	return nil, wrongRequest(c)
}
