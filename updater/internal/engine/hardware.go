package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

// A system carries the drivers of its own machine only: its processor's microcode,
// the firmware its devices load, and what a layer adds for a kind of device, such
// as a desktop's graphics drivers. The installer finds them, and every update finds
// them again, so that a new device gets its driver with the next update. The
// installer image carries all of them.
//
// system-config knows the machine: `system-config drivers` names the packages its
// rules give it and the firmware its loaded drivers ask for. Here, the packages that
// hold that firmware are found.
const (
	// hardwareList is what the machine was last found to need. Updates read it.
	hardwareList = "/etc/system-update.d/hardware.txt"
	// foundEtc holds files the installer image leaves for the installed system's /etc.
	foundEtc    = "/run/system-install/etc"
	firmwareDir = "/usr/lib/firmware"
)

// found is what system-config drivers says.
type found struct {
	Packages []string `json:"packages"`
	Firmware []string `json:"firmware"`
}

// askDrivers asks system-config about the running machine.
func askDrivers() (found, error) {
	var f found
	out, err := exec.Command("system-config", "--json", "drivers").Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			err = fmt.Errorf("%w: %s", err, strings.TrimSpace(string(exit.Stderr)))
		}
		return f, fmt.Errorf("system-config drivers: %w", err)
	}
	if err = json.Unmarshal(out, &f); err != nil {
		return f, fmt.Errorf("system-config drivers: %w", err)
	}
	for _, p := range f.Packages {
		if !validPackage.MatchString(p) {
			return f, fmt.Errorf("system-config drivers: %q is not a package name", p)
		}
	}
	return f, nil
}

// owners finds the packages that hold firmware files: those it found, and the names
// it found no package for.
type owners func(names []string) (pkgs, unknown []string, err error)

// firmwarePaths names the files that may hold a firmware: Arch compresses most.
func firmwarePaths(name string) []string {
	p := filepath.Join(firmwareDir, name)
	return []string{p, p + ".zst", p + ".xz"}
}

// installedOwners looks among installed packages: on the installer image, all
// firmware is installed, and on a system, what it already needs.
func installedOwners(names []string) ([]string, []string, error) {
	var paths, unknown []string
	for _, name := range names {
		found := false
		for _, p := range firmwarePaths(name) {
			if _, err := os.Lstat(p); err == nil {
				paths, found = append(paths, p), true
				break
			}
		}
		if !found {
			unknown = append(unknown, name)
		}
	}
	if len(paths) == 0 {
		return nil, unknown, nil
	}
	// A file no package holds makes pacman fail, after naming the others' owners.
	out, _ := exec.Command("pacman", append([]string{"-Qqo"}, paths...)...).Output()
	return strings.Fields(string(out)), unknown, nil
}

// repositoryOwners looks in the files lists of Arch's core repository, where the
// firmware packages are, for a device the system has no firmware for yet.
func repositoryOwners(conf, db string) owners {
	return func(names []string) ([]string, []string, error) {
		if len(names) == 0 {
			return nil, nil, nil
		}
		base := []string{"--config", conf, "--dbpath", db, "--gpgdir", pacmanKeyring, "--logfile", "/dev/null", "--noconfirm"}
		if out, err := exec.Command("pacman", append(base, "-Fy")...).CombinedOutput(); err != nil {
			return nil, names, fmt.Errorf("the files list of Arch's core repository: %w: %s", err, strings.TrimSpace(string(out)))
		}
		args := append(base, "-F", "--machinereadable")
		for _, name := range names {
			for _, p := range firmwarePaths(name) {
				args = append(args, strings.TrimPrefix(p, "/"))
			}
		}
		// Unknown files make pacman fail, after naming the others' owners.
		out, _ := exec.Command("pacman", args...).Output()
		var pkgs []string
		owned := map[string]bool{}
		for _, line := range strings.Split(string(out), "\n") {
			f := strings.Split(line, "\x00")
			if len(f) == 4 {
				pkgs = append(pkgs, f[1])
				owned["/"+f[3]] = true
			}
		}
		var unknown []string
		for _, name := range names {
			if !slices.ContainsFunc(firmwarePaths(name), func(p string) bool { return owned[p] }) {
				unknown = append(unknown, name)
			}
		}
		return pkgs, unknown, nil
	}
}

// hardwarePackages names what this machine needs, in a stable order. Each owners
// is asked about the firmware the ones before it found no package for.
func hardwarePackages(f found, find ...owners) ([]string, error) {
	pkgs := append([]string(nil), f.Packages...)
	firmware := f.Firmware
	var errs []error
	for _, owner := range find {
		got, unknown, err := owner(firmware)
		errs = append(errs, err)
		pkgs = append(pkgs, got...)
		firmware = unknown
	}
	slices.Sort(pkgs)
	return slices.Compact(pkgs), errors.Join(errs...)
}

// detectHardware finds what the running machine needs.
func detectHardware(find ...owners) ([]string, error) {
	f, err := askDrivers()
	if err != nil {
		return nil, err
	}
	return hardwarePackages(f, find...)
}

// readHardwareList reads what the machine was last found to need.
func readHardwareList(path string) ([]string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var pkgs []string
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(strings.SplitN(line, "#", 2)[0])
		if line == "" {
			continue
		}
		if !validPackage.MatchString(line) {
			return nil, fmt.Errorf("%s: %q is not a package name", path, line)
		}
		pkgs = append(pkgs, line)
	}
	return pkgs, nil
}

func writeHardwareList(path string, pkgs []string) error {
	text := "# The drivers this machine was found to need, by system-update. Each update finds\n# them again; a list of one's own goes in extra-packages.txt.\n" + strings.Join(pkgs, "\n") + "\n"
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	return durableWrite(path, []byte(text), 0644)
}

// updateHardware finds the machine's drivers again for an update, with the files
// lists kept next to the package cache. If that fails, the last list stands.
func updateHardware(cache string) []string {
	files := filepath.Join(filepath.Dir(cache), "files")
	conf := filepath.Join(files, "pacman.conf")
	err := os.MkdirAll(filepath.Join(files, "db"), 0755)
	if err == nil {
		err = durableWrite(conf, []byte("[options]\nArchitecture = x86_64\nSigLevel = Required DatabaseOptional\n[core]\nInclude = /etc/pacman.d/mirrorlist\n"), 0644)
	}
	var pkgs []string
	if err == nil {
		pkgs, err = detectHardware(installedOwners, repositoryOwners(conf, filepath.Join(files, "db")))
	}
	if err == nil {
		if err = writeHardwareList(hardwareList, pkgs); err == nil {
			return pkgs
		}
	}
	last, e := readHardwareList(hardwareList)
	if e != nil && !errors.Is(e, os.ErrNotExist) {
		fmt.Fprintln(os.Stderr, "Warning:", e)
	}
	fmt.Fprintf(os.Stderr, "Warning: the machine's drivers were not found again (%v); the last list stands.\n", err)
	return last
}

// offlineSelection resolves, among the installer image's packages, the ones a system
// with these seeds needs. The image carries every driver; a machine gets its own.
// Seeds the image does not carry are left out, with a warning.
func offlineSelection(work, source string, seeds []string) (map[string]bool, error) {
	dir := filepath.Join(work, "offline-plan")
	for _, p := range []string{"root", "db"} {
		if err := os.MkdirAll(filepath.Join(dir, p), 0755); err != nil {
			return nil, err
		}
	}
	conf := filepath.Join(dir, "pacman.conf")
	// Only names are read here: the archives are checked against the image's
	// manifest and their signatures when they are installed.
	text := "[options]\nArchitecture = x86_64\nSigLevel = Never\n[offline]\nServer = file://" + filepath.Join(source, "packages") + "\n"
	if err := durableWrite(conf, []byte(text), 0600); err != nil {
		return nil, err
	}
	base := []string{"--config", conf, "--root", filepath.Join(dir, "root"), "--dbpath", filepath.Join(dir, "db"), "--logfile", filepath.Join(dir, "log"), "--noconfirm"}
	if out, err := exec.Command("pacman", append(base, "-Sy")...).CombinedOutput(); err != nil {
		return nil, fmt.Errorf("the image's package list: %w: %s", err, strings.TrimSpace(string(out)))
	}
	out, err := exec.Command("pacman", append(base, "-Slq", "offline")...).Output()
	if err != nil {
		return nil, fmt.Errorf("the image's package list: %w", err)
	}
	carried := strings.Fields(string(out))
	var wanted []string
	for _, p := range seeds {
		if slices.Contains(carried, p) {
			wanted = append(wanted, p)
		} else {
			fmt.Fprintf(os.Stderr, "Warning: the installer image does not carry %s; the first update brings it.\n", p)
		}
	}
	out, err = exec.Command("pacman", append(append(base, "-Sp", "--print-format", "%l"), wanted...)...).Output()
	if err != nil {
		return nil, fmt.Errorf("resolving the image's packages for this machine: %w", err)
	}
	keep := map[string]bool{}
	for _, line := range strings.Fields(string(out)) {
		keep[filepath.Base(line)] = true
	}
	return keep, nil
}

// offlineNames are the names of the packages seeds need, from the plan
// offlineSelection made in work; seeds the image does not carry are left out.
func offlineNames(work string, seeds []string) ([]string, error) {
	dir := filepath.Join(work, "offline-plan")
	base := []string{"--config", filepath.Join(dir, "pacman.conf"), "--root", filepath.Join(dir, "root"), "--dbpath", filepath.Join(dir, "db"), "--logfile", filepath.Join(dir, "log"), "--noconfirm"}
	out, err := exec.Command("pacman", append(base, "-Slq", "offline")...).Output()
	if err != nil {
		return nil, fmt.Errorf("the image's package list: %w", err)
	}
	carried := strings.Fields(string(out))
	var wanted []string
	for _, p := range seeds {
		if slices.Contains(carried, p) {
			wanted = append(wanted, p)
		}
	}
	if len(wanted) == 0 {
		return nil, nil
	}
	out, err = exec.Command("pacman", append(append(base, "-Sp", "--print-format", "%n"), wanted...)...).Output()
	if err != nil {
		return nil, fmt.Errorf("resolving the image's packages: %w", err)
	}
	return strings.Fields(string(out)), nil
}

// planParts reports the parts the installation is made of. Only the screen needs
// them: a failure here costs the parts, never the installation.
func planParts(distro Distro, work string, hardware []string) {
	if !progress.on() {
		return
	}
	parts, owner, err := layerParts(distro, func(seeds []string) ([]string, error) { return offlineNames(work, seeds) }, hardware)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Warning: the installation's parts are not shown:", err)
		return
	}
	progress.parts(parts, owner)
}
