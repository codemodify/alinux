// Package firmware updates the firmware of the machine's parts the way UEFI asks: the
// firmware lists what it can update (its System Resource Table, ESRT), new versions come
// from the makers through the Linux Vendor Firmware Service (LVFS), and an update is a
// capsule the firmware installs at the next start.
//
// Nothing is installed unchecked: the metadata and every payload need a signature check
// (a Verifier) and the payload's checksum from the checked metadata. Until goframework
// grows a CMS check (R1000) and a CAB reader (R999), no Verifier exists and updates
// stay off; reading what the machine runs works now.
package firmware

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// ESRT is where Linux shows the firmware's table, below the root.
const ESRT = "sys/firmware/efi/esrt/entries"

// Kind is what a part of the table is.
type Kind int

const (
	Unknown Kind = iota
	System       // the machine's own firmware
	Device       // a device's firmware, updated by the machine's
	FMP          // a device's firmware, through its own Firmware Management Protocol
)

func (k Kind) String() string {
	switch k {
	case System:
		return "The machine's firmware"
	case Device, FMP:
		return "A device's firmware"
	}
	return "Firmware"
}

// Status is how the last update of a part went.
type Status int

const (
	Success Status = iota
	Failed
	NoMemory
	WrongVersion
	BadImage
	AuthError
	NoACPower
	LowBattery
	UnsatisfiedDependencies
)

func (s Status) String() string {
	switch s {
	case Success:
		return "Done"
	case Failed:
		return "Failed"
	case NoMemory:
		return "Failed: not enough memory"
	case WrongVersion:
		return "Failed: this version may not be installed"
	case BadImage:
		return "Failed: the update was damaged"
	case AuthError:
		return "Failed: the maker's signature was not accepted"
	case NoACPower:
		return "Failed: the machine was not on power"
	case LowBattery:
		return "Failed: the battery was too low"
	case UnsatisfiedDependencies:
		return "Failed: another update was needed first"
	}
	return "Failed (" + strconv.Itoa(int(s)) + ")"
}

// Part is one entry of the firmware's table.
type Part struct {
	Class       string // a GUID, lower case: what the updates for this part name
	Kind        Kind
	Version     uint32
	Lowest      uint32 // the lowest version the firmware still takes
	LastVersion uint32 // the version the last update tried; 0 if none was tried
	LastStatus  Status
}

// Parts reads the firmware's table below root ("/" on the machine). A machine without
// UEFI, or whose firmware lists nothing, has no parts and no error.
func Parts(root string) ([]Part, error) {
	dir := filepath.Join(root, ESRT)
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var parts []Part
	for _, e := range entries {
		p, err := readPart(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, fmt.Errorf("firmware table, %s: %w", e.Name(), err)
		}
		parts = append(parts, p)
	}
	slices.SortFunc(parts, func(a, b Part) int {
		if a.Kind != b.Kind {
			return int(a.Kind) - int(b.Kind)
		}
		return strings.Compare(a.Class, b.Class)
	})
	return parts, nil
}

func readPart(dir string) (Part, error) {
	text := func(name string) (string, error) {
		b, err := os.ReadFile(filepath.Join(dir, name))
		return strings.TrimSpace(string(b)), err
	}
	number := func(name string) (uint32, error) {
		s, err := text(name)
		if err != nil {
			return 0, err
		}
		n, err := strconv.ParseUint(s, 0, 32)
		return uint32(n), err
	}
	var p Part
	var err error
	if p.Class, err = text("fw_class"); err != nil {
		return p, err
	}
	p.Class = strings.ToLower(p.Class)
	if !IsGUID(p.Class) {
		return p, fmt.Errorf("fw_class %q is no GUID", p.Class)
	}
	kind, err := number("fw_type")
	if err != nil {
		return p, err
	}
	if kind <= 3 {
		p.Kind = Kind(kind)
	}
	if p.Version, err = number("fw_version"); err != nil {
		return p, err
	}
	// The rest is told by newer firmware only.
	p.Lowest, _ = number("lowest_supported_fw_version")
	p.LastVersion, _ = number("last_attempt_version")
	status, _ := number("last_attempt_status")
	p.LastStatus = Status(status)
	return p, nil
}

// IsGUID says whether s is a GUID as text: 8-4-4-4-12 hex digits.
func IsGUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range s {
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !strings.ContainsRune("0123456789abcdefABCDEF", c) {
				return false
			}
		}
	}
	return true
}
