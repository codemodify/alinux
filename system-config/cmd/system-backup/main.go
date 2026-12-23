// system-backup keeps copies of the person's files on a drive or in a network folder,
// encrypted, by day, week and month (system-config/backup). Settings, Backup, is its
// front; a timer of the person's own runs it each day.
package main

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/codemodify/alinux/system-config/backup"
	"goframework.io/cliflags"
)

// Config is what was chosen, in the person's config folder.
type Config struct {
	To      string   `json:"to"`                // the place: a drive's or a network folder's
	Folders []string `json:"folders,omitempty"` // what is copied: the home at first
	Skip    []string `json:"skip,omitempty"`    // beyond what is always skipped
}

func configFile() string {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if !filepath.IsAbs(dir) {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "system-backup", "config.json")
}

// passphraseFile keeps the passphrase for the daily runs, the person's alone.
func passphraseFile() string {
	dir := os.Getenv("XDG_STATE_HOME")
	if !filepath.IsAbs(dir) {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(dir, "system-backup", "passphrase")
}

func readConfig() (Config, error) {
	var c Config
	data, err := os.ReadFile(configFile())
	if errors.Is(err, os.ErrNotExist) {
		return c, errors.New("no backup is set up: system-backup init --to FOLDER")
	}
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(data, &c); err != nil {
		return c, err
	}
	if len(c.Folders) == 0 {
		home, _ := os.UserHomeDir()
		c.Folders = []string{home}
	}
	return c, nil
}

func writePrivate(name string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		return err
	}
	tmp := name + ".new"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, name)
}

// alwaysSkipped are kept nowhere: what programs make again, the trash, and the apps'
// sandboxes' systems (their data is kept).
var alwaysSkipped = []string{".cache", ".local/share/Trash", ".local/share/system-sandbox/*/generations", ".local/share/system-sandbox/.work", ".local/state/system-backup"}

// skipper says what is not copied: what is always skipped, what was chosen, and the
// backup's own place, if it is among the folders.
func (c Config) skipper() func(string) bool {
	home, _ := os.UserHomeDir()
	to := filepath.Clean(c.To)
	return func(p string) bool {
		if p == to {
			return true
		}
		rel, err := filepath.Rel(home, p)
		if err != nil || strings.HasPrefix(rel, "..") {
			rel = p
		}
		for _, pattern := range append(alwaysSkipped, c.Skip...) {
			if ok, _ := filepath.Match(pattern, rel); ok {
				return true
			}
			if ok, _ := filepath.Match(pattern, p); ok {
				return true
			}
		}
		return false
	}
}

func open() (Config, *backup.Store, error) {
	c, err := readConfig()
	if err != nil {
		return c, nil, err
	}
	pass, err := os.ReadFile(passphraseFile())
	if err != nil {
		return c, nil, fmt.Errorf("the passphrase is not on this machine: system-backup connect --to %s", c.To)
	}
	if _, err := os.Stat(c.To); err != nil {
		return c, nil, fmt.Errorf("%s is not there: is the drive plugged in?", c.To)
	}
	s, err := backup.Open(c.To, strings.TrimSpace(string(pass)))
	return c, s, err
}

// newPassphrase is 24 letters and digits in groups of four, easy to write down.
func newPassphrase() string {
	const letters = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	b := make([]byte, 24)
	rand.Read(b)
	var out strings.Builder
	for i, c := range b {
		if i > 0 && i%4 == 0 {
			out.WriteByte('-')
		}
		out.WriteByte(letters[int(c)%len(letters)])
	}
	return out.String()
}

type initFlags struct {
	To      string `flagName:"to" flagRequired:"true" flagDescription:"The folder of a drive or a network folder"`
	Folders string `flagName:"folders" flagDescription:"The folders to copy, separated by commas; the home when none is named"`
}

type connectFlags struct {
	To string `flagName:"to" flagRequired:"true" flagDescription:"The folder that holds a backup"`
}

type restoreFlags struct {
	Snapshot string `argName:"snapshot" flagRequired:"true" flagDescription:"A snapshot from 'list', or 'last'"`
	Into     string `flagName:"into" flagRequired:"true" flagDescription:"The folder to restore into; each file goes at its own path under it"`
	Path     string `flagName:"path" flagDescription:"Only this file or folder, as it was named"`
}

type listFlags struct {
	JSON bool `flagName:"json" flagDescription:"Write JSON, for other programs"`
}

func commands() (*cliflags.Command, error) {
	root := &cliflags.Command{Name: "system-backup", Description: "Copies of your files on a drive or a network folder, encrypted, by day, week and month",
		Examples: []string{"system-backup init --to /run/media/ann/Backup", "system-backup run", "system-backup list", "system-backup restore last --into /tmp/back --path /home/ann/Documents"}}
	err := root.AddCommand(
		&cliflags.Command{Name: "init", Description: "Set up a new backup in a folder, with a new passphrase, which it writes: keep it somewhere safe", Flags: &initFlags{},
			Handler: func(i *cliflags.Invocation) error {
				f := i.Flags.(*initFlags)
				to, err := filepath.Abs(f.To)
				if err != nil {
					return err
				}
				pass := newPassphrase()
				if _, err := backup.Init(to, pass); err != nil {
					return err
				}
				if err := writePrivate(passphraseFile(), []byte(pass+"\n")); err != nil {
					return err
				}
				var folders []string
				for _, f := range strings.Split(f.Folders, ",") {
					if f = strings.TrimSpace(f); f != "" {
						abs, err := filepath.Abs(f)
						if err != nil {
							return err
						}
						folders = append(folders, abs)
					}
				}
				data, _ := json.MarshalIndent(Config{To: to, Folders: folders}, "", "  ")
				if err := writePrivate(configFile(), data); err != nil {
					return err
				}
				fmt.Println("The passphrase, needed to restore on another machine:", pass)
				return nil
			}},
		&cliflags.Command{Name: "connect", Description: "Use a backup made before, as on a new machine: the passphrase is read from standard input", Flags: &connectFlags{},
			Handler: func(i *cliflags.Invocation) error {
				to, err := filepath.Abs(i.Flags.(*connectFlags).To)
				if err != nil {
					return err
				}
				var pass string
				fmt.Fscanln(os.Stdin, &pass)
				if _, err := backup.Open(to, strings.TrimSpace(pass)); err != nil {
					return err
				}
				if err := writePrivate(passphraseFile(), []byte(strings.TrimSpace(pass)+"\n")); err != nil {
					return err
				}
				data, _ := json.MarshalIndent(Config{To: to}, "", "  ")
				return writePrivate(configFile(), data)
			}},
		&cliflags.Command{Name: "run", Description: "Make a snapshot now, then keep only those of the last days, weeks and months",
			Handler: func(*cliflags.Invocation) error {
				c, s, err := open()
				if err != nil {
					return err
				}
				start := time.Now()
				r, err := s.Backup(c.Folders, c.skipper(), os.Stdout)
				if err != nil {
					return err
				}
				fmt.Printf("%s: %d files, %s, %s new, in %s\n", r.Name, r.Files, size(r.Bytes), size(r.Added), time.Since(start).Round(time.Second))
				removed, freed, err := s.Prune(backup.Kept)
				if len(removed) > 0 {
					fmt.Printf("%d older snapshots removed, %s freed\n", len(removed), size(freed))
				}
				if err == nil && len(r.Skipped) > 0 {
					fmt.Printf("%d could not be read, and were skipped\n", len(r.Skipped))
				}
				return err
			}},
		&cliflags.Command{Name: "list", Description: "The snapshots, the newest last", Flags: &listFlags{},
			Handler: func(i *cliflags.Invocation) error {
				_, s, err := open()
				if err != nil {
					return err
				}
				list, err := s.List()
				if err != nil {
					return err
				}
				if i.Flags.(*listFlags).JSON {
					return json.NewEncoder(os.Stdout).Encode(list)
				}
				for _, in := range list {
					fmt.Printf("%s  %s  %d files, %s\n", in.Name, in.Time.Local().Format("2 January 2006 15:04"), in.Files, size(in.Bytes))
				}
				return nil
			}},
		&cliflags.Command{Name: "restore", Description: "Write a snapshot's files into a folder", Flags: &restoreFlags{},
			Handler: func(i *cliflags.Invocation) error {
				f := i.Flags.(*restoreFlags)
				_, s, err := open()
				if err != nil {
					return err
				}
				name := f.Snapshot
				if name == "last" {
					names, err := s.Names()
					if err != nil || len(names) == 0 {
						return errors.New("there is no snapshot yet")
					}
					name = names[len(names)-1]
				}
				n, err := s.Restore(name, f.Into, f.Path, os.Stdout)
				if err == nil {
					fmt.Printf("%d files restored into %s\n", n, f.Into)
				}
				return err
			}},
		&cliflags.Command{Name: "check", Description: "Read every snapshot and every piece of them, and say what is damaged",
			Handler: func(*cliflags.Invocation) error {
				_, s, err := open()
				if err != nil {
					return err
				}
				if err := s.Check(os.Stdout); err != nil {
					return err
				}
				fmt.Println("All is readable")
				return nil
			}},
		&cliflags.Command{Name: "passphrase", Description: "Write the passphrase, to keep it somewhere safe",
			Handler: func(*cliflags.Invocation) error {
				pass, err := os.ReadFile(passphraseFile())
				if err != nil {
					return errors.New("no backup is set up on this machine")
				}
				fmt.Print(string(pass))
				return nil
			}},
	)
	return root, err
}

func size(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.0f kB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d bytes", n)
}

func main() {
	if err := cliflags.Execute(commands); err != nil {
		fmt.Fprintln(os.Stderr, "system-backup:", err)
		os.Exit(1)
	}
}
