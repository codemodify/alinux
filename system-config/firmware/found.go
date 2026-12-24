package firmware

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// FoundFile keeps what the last look for updates found, for Settings to show without
// asking the network each time.
const FoundFile = "var/lib/system-firmware/updates.json"

// Found is what that file holds.
type Found struct {
	At      time.Time          `json:"at"`
	Updates map[string]Release `json:"updates"`         // by part class
	Known   map[string]string  `json:"known,omitempty"` // the parts the service knows, by class: their names
}

// SaveFound writes what was found below root.
func SaveFound(root string, f Found) error {
	path := filepath.Join(root, FoundFile)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".new"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// LoadFound reads it; never looked is no error, and finds nothing.
func LoadFound(root string) (Found, error) {
	var f Found
	b, err := os.ReadFile(filepath.Join(root, FoundFile))
	if os.IsNotExist(err) {
		return f, nil
	}
	if err != nil {
		return f, err
	}
	return f, json.Unmarshal(b, &f)
}
