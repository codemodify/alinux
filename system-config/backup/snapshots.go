package backup

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	zstd "goframework.io/codecs-compress-zstd"
)

// Entry is one file, folder or link of a snapshot.
type Entry struct {
	Path   string      `json:"path"` // absolute, as it was
	Mode   fs.FileMode `json:"mode"`
	MTime  time.Time   `json:"mtime"`
	Size   int64       `json:"size,omitempty"`
	Link   string      `json:"link,omitempty"`
	Pieces []string    `json:"pieces,omitempty"`
}

// Snapshot is one copy.
type Snapshot struct {
	Time    time.Time `json:"time"`
	Folders []string  `json:"folders"`
	Entries []Entry   `json:"entries"`
}

// Info is what a list of snapshots shows.
type Info struct {
	Name  string
	Time  time.Time
	Files int
	Bytes int64
}

// Report is what a backup did.
type Report struct {
	Name    string
	Files   int
	Bytes   int64 // of the files
	Added   int64 // new in the store, sealed
	Skipped []string
}

const nameLayout = "2006-01-02T150405Z"

func (s *Store) snapshotPath(name string) string { return filepath.Join(s.dir, "snapshots", name) }

// Names are the snapshots, the oldest first.
func (s *Store) Names() ([]string, error) {
	list, err := os.ReadDir(filepath.Join(s.dir, "snapshots"))
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range list {
		if _, err := time.Parse(nameLayout, e.Name()); err == nil {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	return names, nil
}

// Snapshot reads one.
func (s *Store) Snapshot(name string) (*Snapshot, error) {
	if _, err := time.Parse(nameLayout, name); err != nil {
		return nil, fmt.Errorf("no snapshot %q", name)
	}
	sealed, err := os.ReadFile(s.snapshotPath(name))
	if err != nil {
		return nil, err
	}
	packed, err := s.unseal(sealed)
	if err != nil {
		return nil, fmt.Errorf("snapshot %s: %w", name, err)
	}
	data, err := zstd.Decode(nil, packed)
	if err != nil {
		return nil, err
	}
	var snap Snapshot
	return &snap, json.Unmarshal(data, &snap)
}

// List are the snapshots with what each holds, the oldest first.
func (s *Store) List() ([]Info, error) {
	names, err := s.Names()
	if err != nil {
		return nil, err
	}
	var out []Info
	for _, name := range names {
		snap, err := s.Snapshot(name)
		if err != nil {
			return nil, err
		}
		i := Info{Name: name, Time: snap.Time}
		for _, e := range snap.Entries {
			if e.Mode.IsRegular() {
				i.Files++
				i.Bytes += e.Size
			}
		}
		out = append(out, i)
	}
	return out, nil
}

// Backup copies the folders, but what skip says, into a new snapshot. A file the same in
// size and time as in the last snapshot is not read again. A file that cannot be read
// is noted and skipped.
func (s *Store) Backup(folders []string, skip func(path string) bool, progress io.Writer) (Report, error) {
	if progress == nil {
		progress = io.Discard
	}
	before := map[string]Entry{}
	if names, err := s.Names(); err == nil && len(names) > 0 {
		if last, err := s.Snapshot(names[len(names)-1]); err == nil {
			for _, e := range last.Entries {
				before[e.Path] = e
			}
		}
	}
	now := time.Now().UTC()
	snap := Snapshot{Time: now, Folders: folders}
	var r Report
	for _, folder := range folders {
		err := filepath.WalkDir(folder, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				r.Skipped = append(r.Skipped, path)
				fmt.Fprintf(progress, "skipped %s: %v\n", path, err)
				if d != nil && d.IsDir() && path != folder {
					return fs.SkipDir
				}
				return nil
			}
			if skip != nil && path != folder && skip(path) {
				if d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			info, err := d.Info()
			if err != nil {
				r.Skipped = append(r.Skipped, path)
				return nil
			}
			e := Entry{Path: path, Mode: info.Mode(), MTime: info.ModTime().UTC()}
			switch {
			case info.IsDir():
			case info.Mode()&fs.ModeSymlink != 0:
				e.Link, _ = os.Readlink(path)
			case info.Mode().IsRegular():
				e.Size = info.Size()
				if old, ok := before[path]; ok && old.Mode.IsRegular() && old.Size == e.Size && old.MTime.Equal(e.MTime) {
					e.Pieces = old.Pieces
				} else if e.Pieces, err = s.file(path, &r); err != nil {
					r.Skipped = append(r.Skipped, path)
					fmt.Fprintf(progress, "skipped %s: %v\n", path, err)
					return nil
				}
				r.Files++
				r.Bytes += e.Size
				if r.Files%1000 == 0 {
					fmt.Fprintf(progress, "%d files\n", r.Files)
				}
			default:
				return nil // devices, sockets and pipes are not files to keep
			}
			snap.Entries = append(snap.Entries, e)
			return nil
		})
		if err != nil {
			return r, err
		}
	}
	data, err := json.Marshal(snap)
	if err != nil {
		return r, err
	}
	r.Name = now.Format(nameLayout)
	if _, err := os.Stat(s.snapshotPath(r.Name)); err == nil {
		return r, errors.New("a snapshot was made this very second: try again")
	}
	return r, writeFile(s.snapshotPath(r.Name), s.seal(zstd.Encode(nil, data)))
}

// file keeps a file's pieces.
func (s *Store) file(path string, r *Report) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	c := newCutter(f)
	var ids []string
	for {
		piece, err := c.next()
		if err == io.EOF {
			return ids, nil
		}
		if err != nil {
			return nil, err
		}
		id, added, err := s.put(piece)
		if err != nil {
			return nil, err
		}
		r.Added += added
		ids = append(ids, id)
	}
}

// Restore writes a snapshot's files, or those under only, into a folder: each at its
// own path under it (/home/ann/a.txt into /tmp/r is /tmp/r/home/ann/a.txt). With into
// "/", files go back where they were, over what is there.
func (s *Store) Restore(name, into, only string, progress io.Writer) (int, error) {
	if progress == nil {
		progress = io.Discard
	}
	snap, err := s.Snapshot(name)
	if err != nil {
		return 0, err
	}
	only = filepath.Clean(only)
	n := 0
	var folders []Entry
	for _, e := range snap.Entries {
		clean := filepath.Clean(e.Path)
		if !filepath.IsAbs(clean) || clean != e.Path {
			return n, fmt.Errorf("a path that is not plain in the snapshot: %q", e.Path)
		}
		if only != "." && only != "" && clean != only && !strings.HasPrefix(clean, only+"/") {
			continue
		}
		target := filepath.Join(into, clean)
		switch {
		case e.Mode.IsDir():
			if err := os.MkdirAll(target, 0o700); err != nil {
				return n, err
			}
			folders = append(folders, e)
		case e.Mode&fs.ModeSymlink != 0:
			os.MkdirAll(filepath.Dir(target), 0o700)
			os.Remove(target)
			if err := os.Symlink(e.Link, target); err != nil {
				return n, err
			}
		case e.Mode.IsRegular():
			if err := s.restoreFile(e, target); err != nil {
				return n, fmt.Errorf("%s: %w", e.Path, err)
			}
			n++
			if n%1000 == 0 {
				fmt.Fprintf(progress, "%d files\n", n)
			}
		}
	}
	// Folders last: writing in them changed their times. The deepest first.
	slices.Reverse(folders)
	for _, e := range folders {
		target := filepath.Join(into, e.Path)
		os.Chmod(target, e.Mode.Perm())
		os.Chtimes(target, e.MTime, e.MTime)
	}
	return n, nil
}

func (s *Store) restoreFile(e Entry, target string) error {
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return err
	}
	tmp := target + ".restoring"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	for _, id := range e.Pieces {
		data, err := s.get(id)
		if err == nil {
			_, err = f.Write(data)
		}
		if err != nil {
			f.Close()
			os.Remove(tmp)
			return err
		}
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	os.Chmod(tmp, e.Mode.Perm())
	os.Chtimes(tmp, e.MTime, e.MTime)
	return os.Rename(tmp, target)
}

// Keep says which snapshots stay: the newest of each of the last days, weeks and
// months that have one.
type Keep struct{ Days, Weeks, Months int }

// Kept are the default: a week of days, a month of weeks, a year of months.
var Kept = Keep{Days: 7, Weeks: 4, Months: 12}

// Prune removes the snapshots Keep does not keep, then the pieces no snapshot left
// uses. It says what it removed.
func (s *Store) Prune(k Keep) (removed []string, freed int64, err error) {
	names, err := s.Names()
	if err != nil {
		return nil, 0, err
	}
	keep := map[string]bool{}
	pick := func(n int, bucket func(time.Time) string) {
		seen := map[string]bool{}
		for i := len(names) - 1; i >= 0 && len(seen) < n; i-- {
			t, _ := time.Parse(nameLayout, names[i])
			b := bucket(t.Local())
			if !seen[b] {
				seen[b] = true
				keep[names[i]] = true
			}
		}
	}
	pick(k.Days, func(t time.Time) string { return t.Format("2006-01-02") })
	pick(k.Weeks, func(t time.Time) string { y, w := t.ISOWeek(); return fmt.Sprint(y, "w", w) })
	pick(k.Months, func(t time.Time) string { return t.Format("2006-01") })
	if len(names) > 0 {
		keep[names[len(names)-1]] = true // never the last
	}
	used := map[string]bool{}
	for _, name := range names {
		if !keep[name] {
			continue
		}
		snap, err := s.Snapshot(name)
		if err != nil {
			return nil, 0, fmt.Errorf("%s: %w; nothing removed", name, err)
		}
		for _, e := range snap.Entries {
			for _, id := range e.Pieces {
				used[id] = true
			}
		}
	}
	for _, name := range names {
		if !keep[name] {
			if err := os.Remove(s.snapshotPath(name)); err != nil {
				return removed, freed, err
			}
			removed = append(removed, name)
		}
	}
	err = filepath.WalkDir(filepath.Join(s.dir, "chunks"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if !used[d.Name()] {
			if info, err := d.Info(); err == nil {
				freed += info.Size()
			}
			return os.Remove(path)
		}
		return nil
	})
	return removed, freed, err
}

// Check reads every snapshot and every piece they use, and says what is wrong.
func (s *Store) Check(progress io.Writer) error {
	if progress == nil {
		progress = io.Discard
	}
	names, err := s.Names()
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	var bad []string
	for _, name := range names {
		snap, err := s.Snapshot(name)
		if err != nil {
			bad = append(bad, err.Error())
			continue
		}
		for _, e := range snap.Entries {
			for _, id := range e.Pieces {
				if seen[id] {
					continue
				}
				seen[id] = true
				if _, err := s.get(id); err != nil {
					bad = append(bad, e.Path+": "+err.Error())
				}
			}
		}
		fmt.Fprintf(progress, "%s checked\n", name)
	}
	if len(bad) > 0 {
		return errors.New(strings.Join(bad, "\n"))
	}
	return nil
}
