package engine

import (
	"bufio"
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
// A layer names what a kind of device needs in a file in hardwareRules:
//
//	cpu GenuineIntel intel-ucode
//	pci 0300 8086 vulkan-intel intel-media-driver
//
// cpu matches the processor's vendor_id; pci a device's class (its first digits)
// and vendor. The firmware that loaded drivers ask for needs no rule: the package
// that holds it is found.
const (
	hardwareRules = "/usr/share/system-update/hardware.d"
	// hardwareList is what the machine was last found to need. Updates read it.
	hardwareList = "/etc/system-update.d/hardware.txt"
	firmwareDir  = "/usr/lib/firmware"
)

// machine is what is known of the hardware.
type machine struct {
	CPU     string   // vendor_id
	PCI     []pciID  // every PCI device
	Modules []string // loaded kernel modules
}

type pciID struct{ Class, Vendor string } // lowercase hexadecimal, no 0x

type hardwareRule struct {
	Kind, Class, Vendor string
	Packages            []string
}

func readHardwareRules(dir string) ([]hardwareRule, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.rules"))
	if err != nil {
		return nil, err
	}
	slices.Sort(files)
	var rules []hardwareRule
	for _, file := range files {
		b, err := os.ReadFile(file)
		if err != nil {
			return nil, err
		}
		for n, line := range strings.Split(string(b), "\n") {
			f := strings.Fields(strings.SplitN(line, "#", 2)[0])
			if len(f) == 0 {
				continue
			}
			var r hardwareRule
			switch {
			case f[0] == "cpu" && len(f) >= 3:
				r = hardwareRule{Kind: "cpu", Vendor: f[1], Packages: f[2:]}
			case f[0] == "pci" && len(f) >= 4:
				r = hardwareRule{Kind: "pci", Class: strings.ToLower(f[1]), Vendor: strings.ToLower(f[2]), Packages: f[3:]}
			default:
				return nil, fmt.Errorf("%s:%d: not a rule: %q", file, n+1, line)
			}
			for _, p := range r.Packages {
				if !validPackage.MatchString(p) {
					return nil, fmt.Errorf("%s:%d: %q is not a package name", file, n+1, p)
				}
			}
			rules = append(rules, r)
		}
	}
	return rules, nil
}

// matching names the packages that rules give this machine.
func (m machine) matching(rules []hardwareRule) []string {
	var pkgs []string
	for _, r := range rules {
		hit := false
		switch r.Kind {
		case "cpu":
			hit = r.Vendor == m.CPU
		case "pci":
			hit = slices.ContainsFunc(m.PCI, func(d pciID) bool {
				return strings.HasPrefix(d.Class, r.Class) && d.Vendor == r.Vendor
			})
		}
		if hit {
			pkgs = append(pkgs, r.Packages...)
		}
	}
	return pkgs
}

// readMachine reads the running machine's hardware.
func readMachine() (machine, error) {
	var m machine
	f, err := os.Open("/proc/cpuinfo")
	if err != nil {
		return m, err
	}
	s := bufio.NewScanner(f)
	for s.Scan() {
		if k, v, ok := strings.Cut(s.Text(), ":"); ok && strings.TrimSpace(k) == "vendor_id" {
			m.CPU = strings.TrimSpace(v)
			break
		}
	}
	f.Close()
	devices, _ := filepath.Glob("/sys/bus/pci/devices/*")
	for _, d := range devices {
		class, err1 := os.ReadFile(filepath.Join(d, "class"))
		vendor, err2 := os.ReadFile(filepath.Join(d, "vendor"))
		if err1 == nil && err2 == nil {
			m.PCI = append(m.PCI, pciID{hexID(class), hexID(vendor)})
		}
	}
	b, err := os.ReadFile("/proc/modules")
	if err != nil {
		return m, err
	}
	for _, line := range strings.Split(string(b), "\n") {
		if f := strings.Fields(line); len(f) > 0 {
			m.Modules = append(m.Modules, f[0])
		}
	}
	return m, nil
}

func hexID(b []byte) string {
	return strings.ToLower(strings.TrimPrefix(strings.TrimSpace(string(b)), "0x"))
}

// wantedFirmware names the firmware files the loaded modules may ask for.
func wantedFirmware(modules []string) []string {
	var names []string
	for _, module := range modules {
		out, err := output("modinfo", "-F", "firmware", module)
		if err != nil {
			continue // built in, or gone: nothing to load
		}
		for _, name := range strings.Fields(out) {
			if !strings.Contains(name, "..") && !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
	}
	slices.Sort(names)
	return names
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
		base := []string{"--config", conf, "--dbpath", db, "--gpgdir", "/etc/pacman.d/gnupg", "--logfile", "/dev/null", "--noconfirm"}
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
func hardwarePackages(m machine, rules []hardwareRule, firmware []string, find ...owners) ([]string, error) {
	pkgs := m.matching(rules)
	var errs []error
	for _, owner := range find {
		found, unknown, err := owner(firmware)
		errs = append(errs, err)
		pkgs = append(pkgs, found...)
		firmware = unknown
	}
	slices.Sort(pkgs)
	return slices.Compact(pkgs), errors.Join(errs...)
}

// detectHardware finds what the running machine needs.
func detectHardware(find ...owners) ([]string, error) {
	m, err := readMachine()
	if err != nil {
		return nil, err
	}
	rules, err := readHardwareRules(hardwareRules)
	if err != nil {
		return nil, err
	}
	return hardwarePackages(m, rules, wantedFirmware(m.Modules), find...)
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
