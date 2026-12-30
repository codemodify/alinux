package engine

import (
	"bytes"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Distro is a spinoff's definition, see distro-format.md. scripts/build-packages.gos
// turns it into a package named after the spinoff, which holds the definition and
// depends on its parent layer and on the spinoff's packages. A system is that package.
type Distro struct {
	Format int    `json:"format"`
	ID     string `json:"id"`
	Name   string `json:"name"`
	// Parent is the layer the spinoff is made on: alinux (the default) or blinux.
	Parent string `json:"parent,omitempty"`
	// Summary is what the spinoff adds, in a few words, such as "Desktop": the
	// installer's progress names its part "Desktop (clinux)".
	Summary  string        `json:"summary,omitempty"`
	Packages []string      `json:"packages"`
	Source   *DistroSource `json:"source,omitempty"`
	Start    string        `json:"start,omitempty"`
	// Installer, if any, replaces the terminal installer on the installer image.
	Installer *DistroInstaller `json:"installer,omitempty"`
	Disk      struct {
		SystemGiB int `json:"system_gib,omitempty"`
	} `json:"disk,omitzero"`
	Defaults struct {
		Hostname string `json:"hostname,omitempty"`
		Language string `json:"language,omitempty"`
		// User and Password start the installer's form: a first user and password
		// that the person may keep or change.
		User     string `json:"user,omitempty"`
		Password string `json:"password,omitempty"`
	} `json:"defaults,omitzero"`
}

// DistroInstaller is a spinoff's own installer: the packages it needs on the image,
// and the program the first console runs. The terminal installer stays as the
// fallback, for when that program fails.
type DistroInstaller struct {
	Packages []string `json:"packages"`
	Command  string   `json:"command"`
}

var validCommand = regexp.MustCompile(`^(/usr/(lib|bin)/)?[a-z0-9][a-z0-9/._-]{0,99}$`)

// DistroSource is a spinoff's update channel: the address of its signed package
// repository, and the fingerprint of the key that signs it. The build refuses a key that
// is not the one it signs with, and machines check every package and the repository's
// index against the keys they trust.
type DistroSource struct {
	URL string `json:"url"`
	Key string `json:"key"`
	// SecureBoot is the certificate, in PEM, of the key that signs the installer
	// image. Machines with keys of their own add it to their firmware's database,
	// so that the image starts there with Secure Boot on (the owner, 2026-12-25).
	SecureBoot string `json:"secure_boot,omitempty"`
}

// releaseCertificate is the certificate the installer image is signed with, in
// DER, or nil.
func (d Distro) releaseCertificate() []byte {
	if d.Source == nil || d.Source.SecureBoot == "" {
		return nil
	}
	block, _ := pem.Decode([]byte(d.Source.SecureBoot))
	if block == nil || block.Type != "CERTIFICATE" {
		return nil
	}
	if _, err := x509.ParseCertificate(block.Bytes); err != nil {
		return nil
	}
	return block.Bytes
}

var (
	validSourceURL = regexp.MustCompile(`^https?://[A-Za-z0-9.-]+(:[0-9]{1,5})?(/[A-Za-z0-9._~-]+)*/?$`)
	validSourceKey = regexp.MustCompile(`^[0-9A-F]{40}$`)
)

// server is where updates take the layers' and the spinoff's own packages: the update
// channel, or else the copy the installer left on the machine.
func (d Distro) server() string {
	if d.Source != nil {
		return strings.TrimSuffix(d.Source.URL, "/")
	}
	return "file://" + ownRepository
}

const (
	distroFile      = "usr/lib/system-update/distro.json"   // in an installed system
	imageDistroFile = "usr/share/system-update/distro.json" // on the installer image
)

var (
	validDefaultUser = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,30}$`)
	validDistroID    = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)
	validDistroName  = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N} ._+-]{0,59}$`)
)

// layers are the systems spinoffs are made on, each with the one below it.
var layers = map[string]string{"alinux": "", "blinux": "alinux"}

// readDistro reads a system's definition. Without one the system is a layer itself:
// the one the file "layer" next to it names, written by that layer's package, or alinux.
// A layer's release names its update channel in "source-LAYER.json" next to it: its
// package has it on an installed system, and its installer image beside the "layer" file.
func readDistro(path string) (Distro, error) {
	text, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		id := "alinux"
		if b, err := os.ReadFile(filepath.Join(filepath.Dir(path), "layer")); err == nil {
			id = strings.TrimSpace(string(b))
		}
		if _, ok := layers[id]; !ok {
			return Distro{}, fmt.Errorf("%q is not a layer", id)
		}
		d := Distro{Format: 1, ID: id, Name: id, Parent: layers[id]}
		if b, err := os.ReadFile(filepath.Join(filepath.Dir(path), "source-"+id+".json")); err == nil {
			dec := json.NewDecoder(bytes.NewReader(b))
			dec.DisallowUnknownFields()
			var source DistroSource
			if err := dec.Decode(&source); err != nil {
				return Distro{}, fmt.Errorf("%s's update channel: %w", id, err)
			}
			d.Source = &source
		} else if !errors.Is(err, os.ErrNotExist) {
			return Distro{}, err
		}
		return d, d.complete()
	}
	if err != nil {
		return Distro{}, err
	}
	d, err := readDefinition(text, false)
	if err != nil {
		return d, fmt.Errorf("%s: %w", path, err)
	}
	return d, nil
}

// parseDistro checks a definition for the build: a field it does not know is an error.
func parseDistro(text []byte) (Distro, error) { return readDefinition(text, true) }

// readDefinition reads a definition. On a machine it skips the fields it does not
// know: a new system may bring a definition with fields added after this updater, and
// the updater must still be able to install it.
func readDefinition(text []byte, strict bool) (Distro, error) {
	var d Distro
	decoder := json.NewDecoder(bytes.NewReader(text))
	if strict {
		decoder.DisallowUnknownFields()
	}
	if err := decoder.Decode(&d); err != nil {
		return d, err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return d, errors.New("there is text after the definition")
	}
	if _, ok := layers[d.ID]; ok {
		return d, fmt.Errorf("the id %q is a layer's own", d.ID)
	}
	if d.Parent == "" {
		d.Parent = "alinux"
	}
	if _, ok := layers[d.Parent]; !ok {
		return d, errors.New("parent is alinux or blinux")
	}
	if d.Packages == nil {
		return d, errors.New("packages is missing")
	}
	return d, d.complete()
}

// complete checks a definition and fills in what it leaves out.
func (d *Distro) complete() error {
	if d.Start == "" {
		d.Start = "terminal"
	}
	if d.Disk.SystemGiB == 0 {
		d.Disk.SystemGiB = 4
	}
	if d.Defaults.Hostname == "" {
		d.Defaults.Hostname = d.ID
	}
	if d.Defaults.Language == "" {
		d.Defaults.Language = "en_US.UTF-8"
	}
	switch {
	case d.Format != 1:
		return fmt.Errorf("format %d is not supported", d.Format)
	case !validDistroID.MatchString(d.ID):
		return errors.New("id has lowercase letters, digits and hyphens")
	case !validDistroName.MatchString(d.Name):
		return errors.New("name is missing or has unusual characters")
	case d.Source != nil && (!validSourceURL.MatchString(d.Source.URL) || strings.Contains(d.Source.URL, "/..")):
		return errors.New("source.url is the http or https address of the repository")
	case d.Source != nil && !validSourceKey.MatchString(d.Source.Key):
		return errors.New("source.key is the signing key's fingerprint: 40 hexadecimal capitals")
	case d.Source != nil && d.Source.SecureBoot != "" && d.releaseCertificate() == nil:
		return errors.New("source.secure_boot is a certificate in PEM")
	case d.Start != "terminal" && d.Start != "graphical":
		return errors.New("start is terminal or graphical")
	case d.Disk.SystemGiB < 4 || d.Disk.SystemGiB > 200:
		return errors.New("disk.system_gib is 4 to 200")
	case !validHostname.MatchString(d.Defaults.Hostname):
		return errors.New("defaults.hostname is not a machine name")
	case d.Defaults.User != "" && (!validDefaultUser.MatchString(d.Defaults.User) || d.Defaults.User == "root"):
		return errors.New("defaults.user is a user name: a lowercase letter, then lowercase letters, digits, _ and -")
	case len(d.Defaults.Password) > 64 || strings.ContainsFunc(d.Defaults.Password, func(r rune) bool { return r < ' ' || r == 0x7f }):
		return errors.New("defaults.password is at most 64 characters, none of them a control character")
	}
	for i, name := range d.Packages {
		if !validPackage.MatchString(name) || name == d.ID || slices.Contains(d.Packages[:i], name) {
			return fmt.Errorf("packages: %q is not a package name, or is there twice", name)
		}
	}
	if i := d.Installer; i != nil {
		if !validCommand.MatchString(i.Command) || strings.Contains(i.Command, "..") {
			return errors.New("installer.command is a program's name, or its path in /usr/bin or /usr/lib")
		}
		if len(i.Packages) == 0 {
			return errors.New("installer.packages names the packages with the installer")
		}
		for j, name := range i.Packages {
			if !validPackage.MatchString(name) || name == d.ID || slices.Contains(i.Packages[:j], name) {
				return fmt.Errorf("installer.packages: %q is not a package name, or is there twice", name)
			}
		}
	}
	return nil
}

// minimumDisk is room for the boot partition (512 MiB), both systems and 5 GiB of data.
func (d Distro) minimumDisk() int64 { return 512<<20 + int64(2*d.Disk.SystemGiB+5)<<30 }

// osRelease names the system, and the layers below it down to Arch.
func (d Distro) osRelease() string {
	like := []string{}
	for p := d.Parent; p != ""; p = layers[p] {
		like = append(like, p)
	}
	like = append(like, "arch")
	return fmt.Sprintf("NAME=%q\nID=%s\nID_LIKE=%q\nPRETTY_NAME=%q\n", d.Name, d.ID, strings.Join(like, " "), d.Name)
}

func (d Distro) target() string {
	if d.Start == "graphical" {
		return "graphical.target"
	}
	return "multi-user.target"
}

// checkDistro prints a valid definition with everything filled in, for the build.
func checkDistro(args []string) error {
	if len(args) != 1 {
		return errors.New("usage: system-update internal-distro FILE")
	}
	text, err := os.ReadFile(filepath.Clean(args[0]))
	if err != nil {
		return err
	}
	d, err := parseDistro(text)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(d)
}
