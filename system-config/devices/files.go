package devices

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Device files say what to do with a device when it appears, as systemd's unit files
// say what to start: one file a device, in FilesDir, in the order of their names.
//
//	# /etc/system-config/devices/photos.device
//	[Match]
//	Kind=disk
//	Label=PHOTOS
//	Serial=4C530001*
//
//	[Device]
//	Open=yes
//
// Every key of [Match] must fit the device; a value may hold the wildcards of
// filepath.Match. The keys a device has depend on its kind: Kind, Label, Serial,
// Model, Maker, Vendor, Product, Format, Bus. [Device] holds what to do; what a key means
// is the business of the part of system-config that handles the kind.
const FilesDir = "/etc/system-config/devices"

// File is one device file.
type File struct {
	Name   string            // the file's name, without .device
	Match  map[string]string // key → pattern
	Device map[string]string // key → value
}

// UserDir is where a person keeps device files of their own, under their home: they
// come after the machine's, so theirs win for what the person's session does.
const UserDir = ".config/system-config/devices"

// ReadFiles reads the device files of folders, in order; a folder that is not there
// has none. A file that cannot be read is left out and named in the error: the
// others still count.
func ReadFiles(dirs ...string) ([]File, error) {
	var files []File
	var bad []error
	for _, dir := range dirs {
		names, err := filepath.Glob(filepath.Join(dir, "*.device"))
		if err != nil {
			return nil, err
		}
		slices.Sort(names)
		for _, name := range names {
			f, err := readFile(name)
			if err != nil {
				bad = append(bad, err)
				continue
			}
			files = append(files, f)
		}
	}
	return files, errors.Join(bad...)
}

func readFile(path string) (File, error) {
	f := File{Name: strings.TrimSuffix(filepath.Base(path), ".device"), Match: map[string]string{}, Device: map[string]string{}}
	r, err := os.Open(path)
	if err != nil {
		return f, err
	}
	defer r.Close()
	group := ""
	lines := bufio.NewScanner(r)
	for n := 1; lines.Scan(); n++ {
		line := strings.TrimSpace(lines.Text())
		switch {
		case line == "" || line[0] == '#' || line[0] == ';':
		case line == "[Match]" || line == "[Device]":
			group = line
		case strings.HasPrefix(line, "["):
			return f, fmt.Errorf("%s:%d: unknown group %s", path, n, line)
		default:
			k, v, ok := strings.Cut(line, "=")
			k, v = strings.TrimSpace(k), strings.TrimSpace(v)
			switch {
			case !ok || k == "":
				return f, fmt.Errorf("%s:%d: not a setting: %q", path, n, line)
			case group == "":
				return f, fmt.Errorf("%s:%d: a setting before [Match] or [Device]", path, n)
			case group == "[Match]":
				if _, err := filepath.Match(v, ""); err != nil {
					return f, fmt.Errorf("%s:%d: %q is not a pattern", path, n, v)
				}
				f.Match[k] = v
			default:
				f.Device[k] = v
			}
		}
	}
	if err := lines.Err(); err != nil {
		return f, err
	}
	if len(f.Match) == 0 {
		return f, fmt.Errorf("%s: no [Match]: it would be every device", path)
	}
	return f, nil
}

// Matches says whether every key of [Match] fits the device's properties.
func (f File) Matches(properties map[string]string) bool {
	for k, pattern := range f.Match {
		value, ok := properties[k]
		if !ok {
			return false
		}
		if hit, _ := filepath.Match(pattern, value); !hit {
			return false
		}
	}
	return true
}

// Settings is what the files that fit a device say, a later file over an earlier one.
func Settings(files []File, properties map[string]string) map[string]string {
	out := map[string]string{}
	for _, f := range files {
		if f.Matches(properties) {
			for k, v := range f.Device {
				out[k] = v
			}
		}
	}
	return out
}
