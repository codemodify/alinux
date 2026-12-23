package fingerprint

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
)

// Folder keeps each person's fingers: Folder/UID/FINGER.json, root's alone.
const Folder = "/var/lib/system-fingerprint"

// Fingers are the names fingers go by, as fprintd named them.
var Fingers = []string{
	"right-index-finger", "left-index-finger", "right-thumb", "left-thumb",
	"right-middle-finger", "left-middle-finger", "right-ring-finger", "left-ring-finger",
	"right-little-finger", "left-little-finger",
}

// Store keeps enrolled fingers in a folder.
type Store struct{ Folder string }

type enrolled struct {
	Reader   string `json:"reader"` // the device's Name: a finger is checked on the reader it was read by
	Template []byte `json:"template"`
}

func (s Store) dir(uid int) string { return filepath.Join(s.Folder, strconv.Itoa(uid)) }

// List names the person's fingers enrolled on a reader, in Fingers' order.
func (s Store) List(uid int, reader string) []string {
	var out []string
	for _, f := range Fingers {
		if e, err := s.read(uid, f); err == nil && e.Reader == reader {
			out = append(out, f)
		}
	}
	return out
}

func (s Store) read(uid int, finger string) (enrolled, error) {
	var e enrolled
	b, err := os.ReadFile(filepath.Join(s.dir(uid), finger+".json"))
	if err != nil {
		return e, err
	}
	return e, json.Unmarshal(b, &e)
}

// Templates are those of the person's fingers on a reader, with their names.
func (s Store) Templates(uid int, reader string) (names []string, templates [][]byte) {
	for _, f := range s.List(uid, reader) {
		if e, err := s.read(uid, f); err == nil {
			names, templates = append(names, f), append(templates, e.Template)
		}
	}
	return names, templates
}

// Save keeps a finger, in place of any before.
func (s Store) Save(uid int, finger, reader string, template []byte) error {
	if !slices.Contains(Fingers, finger) {
		return errors.New("no such finger: " + finger)
	}
	if err := os.MkdirAll(s.dir(uid), 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(enrolled{Reader: reader, Template: template})
	if err != nil {
		return err
	}
	path := filepath.Join(s.dir(uid), finger+".json")
	if err := os.WriteFile(path+".new", b, 0o600); err != nil {
		return err
	}
	return os.Rename(path+".new", path)
}

// Remove forgets a finger, and gives its template back for the reader to forget too.
func (s Store) Remove(uid int, finger string) ([]byte, error) {
	if !slices.Contains(Fingers, finger) {
		return nil, errors.New("no such finger: " + finger)
	}
	e, err := s.read(uid, finger)
	if err != nil {
		return nil, err
	}
	return e.Template, os.Remove(filepath.Join(s.dir(uid), finger+".json"))
}
