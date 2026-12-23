package linux

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	. "github.com/codemodify/alinux/system-config/settings"
)

// backups is the front of system-backup: where the copies of the person's files go, the
// snapshots there, a copy now, and a restore. system-backup does the work.
type backups struct {
	h      *Host
	config string // XDG_CONFIG_HOME
	home   string
}

const backupTool = "system-backup"

func (backups) About() Area {
	return Area{ID: "backup", Title: "Backup", Help: "Copies of your files on a drive or a network folder, encrypted"}
}

func (p backups) place() string {
	var c struct {
		To string `json:"to"`
	}
	json.Unmarshal([]byte(p.h.read(filepath.Join(p.config, "system-backup", "config.json"))), &c)
	return c.To
}

type backupInfo struct {
	Name  string
	Time  time.Time
	Files int
	Bytes int64
}

func (p backups) Read(ctx context.Context) ([]Section, error) {
	to := p.place()
	where := Section{ID: "place", Title: "Backup",
		Help:   "Each day, a copy of your home goes there, encrypted: it keeps a week of days, a month of weeks and a year of months. Only what changed is copied again",
		Fields: []Field{{ID: "to", Title: "Copies go to", Kind: Text, ReadOnly: true}, {ID: "state", Title: "Last copy", Kind: Text, ReadOnly: true}}}
	setup := []Field{{ID: "folder", Title: "Folder", Kind: Text, Required: true, Help: "On a drive, or a network folder; a folder system-backup is made in it"}}
	if to == "" {
		where.Records = single(Values{"to": "Nowhere yet", "state": "None"})
		where.Actions = []Action{
			{ID: "setup", Title: "Set up a backup", Fields: setup, Help: "Makes a passphrase, which is shown once here: write it down, it is needed to restore on another machine"},
			{ID: "connect", Title: "Use a backup made before", Fields: append(setup, Field{ID: "passphrase", Title: "Passphrase", Kind: Secret, Required: true})},
		}
		return []Section{where}, nil
	}
	snaps := Section{ID: "snapshots", Title: "Snapshots", List: true, None: "No copy yet",
		Fields: []Field{{ID: "files", Title: "Files", Kind: Text, ReadOnly: true}}}
	state := "None yet"
	out, err := p.h.Run(ctx, "", backupTool, "list", "--json")
	var list []backupInfo
	if err != nil {
		state = "Not reachable: " + firstLine(err.Error())
	} else if json.Unmarshal([]byte(out), &list) == nil && len(list) > 0 {
		last := list[len(list)-1]
		state = last.Time.Local().Format("Monday 2 January 2006, 15:04")
	}
	for i := len(list) - 1; i >= 0; i-- {
		in := list[i]
		snaps.Records = append(snaps.Records, Record{Key: in.Name, Title: in.Time.Local().Format("2 January 2006, 15:04"),
			Values: Values{"files": fmt.Sprintf("%d files, %s", in.Files, bytesWords(in.Bytes))},
			Actions: []Action{{ID: "restore", Title: "Restore", Long: true,
				Help: "Each file goes into the folder at its own path; nothing of yours is replaced",
				Fields: []Field{
					{ID: "into", Title: "Into the folder", Kind: Text, Required: true, Default: filepath.Join(p.home, "Restored")},
					{ID: "path", Title: "Only this file or folder", Kind: Text, Help: "As it was named, for example " + filepath.Join(p.home, "Documents") + "; all when empty"},
				}}}})
	}
	where.Records = single(Values{"to": to, "state": state})
	where.Actions = []Action{
		{ID: "now", Title: "Copy now", Long: true},
		{ID: "check", Title: "Check the copies", Long: true, Shows: true, Help: "Reads every piece back"},
		{ID: "passphrase", Title: "Show the passphrase", Shows: true},
		{ID: "setup", Title: "Copy somewhere else", Fields: setup, Confirm: "Start a new backup there? The copies made so far stay where they are."},
	}
	return []Section{where, snaps}, nil
}

func firstLine(s string) string { line, _, _ := strings.Cut(s, "\n"); return line }

func bytesWords(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	}
	return fmt.Sprintf("%d kB", (n+1023)>>10)
}

func (p backups) Apply(ctx context.Context, c Change) (*Request, error) {
	folder := func() (string, error) {
		f := strings.TrimSpace(c.Values["folder"])
		if !filepath.IsAbs(f) {
			return "", Errorf("folder", "a whole path, from /")
		}
		if !p.h.exists(f) {
			return "", Errorf("folder", "%s is not there: is the drive plugged in?", f)
		}
		return filepath.Clean(f), nil
	}
	switch c.Section + "/" + c.Action {
	case "place/setup":
		f, err := folder()
		if err != nil {
			return nil, err
		}
		return nil, p.h.Stream(ctx, c.Output, backupTool, "init", "--to", f)
	case "place/connect":
		f, err := folder()
		if err != nil {
			return nil, err
		}
		_, err = p.h.Run(ctx, c.Values["passphrase"]+"\n", backupTool, "connect", "--to", f)
		return nil, err
	case "place/now":
		return nil, p.h.Stream(ctx, c.Output, backupTool, "run")
	case "place/check":
		return nil, p.h.Stream(ctx, c.Output, backupTool, "check")
	case "place/passphrase":
		return nil, p.h.Stream(ctx, c.Output, backupTool, "passphrase")
	case "snapshots/restore":
		into := strings.TrimSpace(c.Values["into"])
		if !filepath.IsAbs(into) {
			return nil, Errorf("into", "a whole path, from /")
		}
		args := []string{"restore", c.Key, "--into", into}
		if path := strings.TrimSpace(c.Values["path"]); path != "" {
			args = append(args, "--path", path)
		}
		return nil, p.h.Stream(ctx, c.Output, backupTool, args...)
	}
	return nil, wrongRequest(c)
}
