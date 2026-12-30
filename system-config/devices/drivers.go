package devices

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// The drivers a machine gets for its kind of hardware. A layer names them in a file
// of rules in the folder RulesDir:
//
//	cpu GenuineIntel intel-ucode         a processor's vendor_id
//	pci 0300 8086 vulkan-intel           a PCI device's class (its first digits) and vendor,
//	pci 03 10de:1e00-ffff nvidia-open    and its products from one ID to another, if given
//	usb 0b95 ax88179-firmware            a USB device's vendor, and its product if given: usb 0b95:1790
//
// The firmware that loaded drivers ask for needs no rule: Firmware names it, and
// system-update finds the packages that hold it.
const RulesDir = "/usr/share/system-config/hardware.d"

// Rule gives packages to a kind of hardware.
type Rule struct {
	Kind     string // "cpu", "pci" or "usb"
	Class    string // pci: the start of the class
	Vendor   string // cpu: the vendor_id; pci and usb: the vendor's ID
	Product  string // usb: the product's ID, or "" for all of the vendor's; pci: the first of its products, or ""
	Last     string // pci: the last of its products, when Product is given
	Packages []string
}

var packageName = regexp.MustCompile(`^[a-z0-9@_+][a-z0-9@._+-]*$`)
var hexDigits = regexp.MustCompile(`^[0-9a-f]+$`)

// productID is a PCI product's ID as Device holds it: four digits, so that they
// compare in order as text.
var productID = regexp.MustCompile(`^[0-9a-f]{4}$`)

// ReadRules reads the rules files of a folder, in the order of their names.
func ReadRules(dir string) ([]Rule, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.rules"))
	if err != nil {
		return nil, err
	}
	slices.Sort(files)
	var rules []Rule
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
			var r Rule
			bad := fmt.Errorf("%s:%d: not a rule: %q", file, n+1, line)
			switch {
			case f[0] == "cpu" && len(f) >= 3:
				r = Rule{Kind: "cpu", Vendor: f[1], Packages: f[2:]}
			case f[0] == "pci" && len(f) >= 4:
				vendor, products, ranged := strings.Cut(strings.ToLower(f[2]), ":")
				r = Rule{Kind: "pci", Class: strings.ToLower(f[1]), Vendor: vendor, Packages: f[3:]}
				if ranged {
					var dash bool
					if r.Product, r.Last, dash = strings.Cut(products, "-"); !dash || !productID.MatchString(r.Product) || !productID.MatchString(r.Last) || r.Last < r.Product {
						return nil, bad
					}
				}
				if !hexDigits.MatchString(r.Class) || !hexDigits.MatchString(r.Vendor) {
					return nil, bad
				}
			case f[0] == "usb" && len(f) >= 3:
				vendor, product, _ := strings.Cut(strings.ToLower(f[1]), ":")
				r = Rule{Kind: "usb", Vendor: vendor, Product: product, Packages: f[2:]}
				if !hexDigits.MatchString(r.Vendor) || r.Product != "" && !hexDigits.MatchString(r.Product) {
					return nil, bad
				}
			default:
				return nil, bad
			}
			for _, p := range r.Packages {
				if !packageName.MatchString(p) {
					return nil, fmt.Errorf("%s:%d: %q is not a package name", file, n+1, p)
				}
			}
			rules = append(rules, r)
		}
	}
	return rules, nil
}

// Matches says whether the rule is for this machine.
func (r Rule) Matches(m Machine) bool {
	switch r.Kind {
	case "cpu":
		return r.Vendor == m.CPU
	case "pci":
		return slices.ContainsFunc(m.Devices, func(d Device) bool {
			return d.Bus == "pci" && strings.HasPrefix(d.Class, r.Class) && d.Vendor == r.Vendor &&
				(r.Product == "" || d.Product >= r.Product && d.Product <= r.Last)
		})
	case "usb":
		return slices.ContainsFunc(m.Devices, func(d Device) bool {
			return d.Bus == "usb" && d.Vendor == r.Vendor && (r.Product == "" || d.Product == r.Product)
		})
	}
	return false
}

// Packages names what the rules give the machine, sorted, once each.
func (m Machine) Packages(rules []Rule) []string {
	var out []string
	for _, r := range rules {
		if r.Matches(m) {
			out = append(out, r.Packages...)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// AllPackages names what any machine may get: what an installer image carries.
func AllPackages(rules []Rule) []string {
	var out []string
	for _, r := range rules {
		out = append(out, r.Packages...)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// Firmware names the firmware files the loaded modules may ask for, as modinfo
// tells them.
func (m Machine) Firmware() []string {
	var names []string
	for _, module := range m.Modules {
		out, err := exec.Command("modinfo", "-F", "firmware", module).Output()
		if err != nil {
			continue // built in, or gone: nothing to load
		}
		for _, name := range strings.Fields(string(out)) {
			if !strings.Contains(name, "..") && !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
	}
	slices.Sort(names)
	return names
}
