package backup

import (
	"bytes"
	"crypto/rand"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func tree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o640); err != nil {
			t.Fatal(err)
		}
	}
}

// A backup and its restore: every file as it was, with its mode, links kept, what is
// skipped left out; nothing of the files can be read in the store.
func TestBackupAndRestore(t *testing.T) {
	home, place, into := t.TempDir(), t.TempDir(), t.TempDir()
	big := make([]byte, 5<<20)
	rand.Read(big)
	tree(t, home, map[string]string{"notes/a.txt": "the secret recipe", "notes/deep/b.txt": "", ".cache/x": "skip me", "big.bin": string(big)})
	os.Symlink("notes/a.txt", filepath.Join(home, "link"))
	os.Chmod(filepath.Join(home, "notes/a.txt"), 0o600)

	s, err := Init(place, "correct horse")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Init(place, "again"); err == nil {
		t.Error("a second backup over the first")
	}
	skip := func(p string) bool { return filepath.Base(p) == ".cache" }
	r, err := s.Backup([]string{home}, skip, nil)
	if err != nil {
		t.Fatal(err)
	}
	if r.Files != 3 || r.Added == 0 {
		t.Fatal(r)
	}
	// Nothing in the store says what the files hold.
	filepath.WalkDir(place, func(p string, d fs.DirEntry, err error) error {
		if d != nil && !d.IsDir() {
			data, _ := os.ReadFile(p)
			if bytes.Contains(data, []byte("secret recipe")) || bytes.Contains(data, []byte("notes")) {
				t.Errorf("%s shows the files", p)
			}
		}
		return nil
	})

	if _, err := Open(place, "wrong"); !errors.Is(err, ErrPassphrase) {
		t.Fatal("a wrong passphrase", err)
	}
	if _, err := Open(t.TempDir(), "x"); !errors.Is(err, ErrNoStore) {
		t.Fatal(err)
	}
	s, err = Open(place, "correct horse")
	if err != nil {
		t.Fatal(err)
	}
	n, err := s.Restore(r.Name, into, "", nil)
	if err != nil || n != 3 {
		t.Fatal(n, err)
	}
	back := filepath.Join(into, home)
	if data, _ := os.ReadFile(filepath.Join(back, "notes/a.txt")); string(data) != "the secret recipe" {
		t.Error(string(data))
	}
	if data, _ := os.ReadFile(filepath.Join(back, "big.bin")); !bytes.Equal(data, big) {
		t.Error("the large file is not the same")
	}
	if st, _ := os.Stat(filepath.Join(back, "notes/a.txt")); st.Mode().Perm() != 0o600 {
		t.Error(st.Mode())
	}
	if l, _ := os.Readlink(filepath.Join(back, "link")); l != "notes/a.txt" {
		t.Error("the link", l)
	}
	if _, err := os.Stat(filepath.Join(back, ".cache")); err == nil {
		t.Error("what was skipped came back")
	}
	if err := s.Check(nil); err != nil {
		t.Fatal(err)
	}
}

// A second backup keeps only what changed: a file the same is not read again, and a
// change inside a large file leaves most of its pieces as they were.
func TestBackupKeepsOnlyWhatChanged(t *testing.T) {
	home, place := t.TempDir(), t.TempDir()
	big := make([]byte, 12<<20)
	rand.Read(big)
	tree(t, home, map[string]string{"big.bin": string(big), "small.txt": "one"})
	s, _ := Init(place, "pw")
	first, err := s.Backup([]string{home}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(1100 * time.Millisecond) // a snapshot a second
	copy(big[6<<20:], []byte("a change in the middle"))
	os.WriteFile(filepath.Join(home, "big.bin"), big, 0o644)
	second, err := s.Backup([]string{home}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if second.Added*3 > first.Added {
		t.Errorf("a small change added %d of %d", second.Added, first.Added)
	}
	list, _ := s.List()
	if len(list) != 2 || list[1].Files != 2 {
		t.Fatal(list)
	}
}

// Pruning keeps the newest of each day, week and month, and the pieces they use.
func TestPrune(t *testing.T) {
	home, place := t.TempDir(), t.TempDir()
	tree(t, home, map[string]string{"a": "first"})
	s, _ := Init(place, "pw")
	r, err := s.Backup([]string{home}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Older snapshots: the same, named as if made on other days.
	data, _ := os.ReadFile(s.snapshotPath(r.Name))
	day := time.Now().UTC()
	var made []string
	for i := 1; i <= 40; i++ {
		name := day.AddDate(0, 0, -i).Format(nameLayout)
		os.WriteFile(s.snapshotPath(name), data, 0o600)
		made = append(made, name)
	}
	removed, _, err := s.Prune(Keep{Days: 7, Weeks: 4, Months: 2})
	if err != nil {
		t.Fatal(err)
	}
	names, _ := s.Names()
	if len(removed) == 0 || len(names)+len(removed) != 41 || len(names) > 7+4+2 {
		t.Fatal(len(names), len(removed))
	}
	if !strings.Contains(strings.Join(names, " "), r.Name) {
		t.Error("the last snapshot removed")
	}
	if err := s.Check(nil); err != nil {
		t.Fatal("a piece still used was removed:", err)
	}
	n, err := s.Restore(r.Name, t.TempDir(), "", nil)
	if err != nil || n != 1 {
		t.Fatal(n, err)
	}
}

// A damaged piece is found by the check, and a restore of it fails rather than
// writing something else.
func TestDamage(t *testing.T) {
	home, place := t.TempDir(), t.TempDir()
	tree(t, home, map[string]string{"a": "content"})
	s, _ := Init(place, "pw")
	r, _ := s.Backup([]string{home}, nil, nil)
	filepath.WalkDir(filepath.Join(place, Folder, "chunks"), func(p string, d fs.DirEntry, err error) error {
		if !d.IsDir() {
			data, _ := os.ReadFile(p)
			data[len(data)-1] ^= 1
			os.WriteFile(p, data, 0o600)
		}
		return nil
	})
	if s.Check(nil) == nil {
		t.Error("the damage not found")
	}
	if _, err := s.Restore(r.Name, t.TempDir(), "", nil); err == nil {
		t.Error("a damaged file restored")
	}
}
