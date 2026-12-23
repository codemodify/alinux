package firmware

import (
	"crypto/sha1"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf16"
)

// Hardware ids name a machine model the way Windows' ComputerHardwareIds does (and fwupd
// after it): GUIDs hashed from the board's SMBIOS strings, from the most precise (model,
// SKU and firmware version) to the least (the maker alone). LVFS uses them to say which
// machines an update is for.

// DMI is where Linux shows the SMBIOS strings, below the root; they are readable by all.
const DMI = "sys/class/dmi/id"

// chids are the fields of each hardware id, HardwareID-00 to -14.
var chids = [15][]string{
	{"Manufacturer", "Family", "ProductName", "ProductSku", "BiosVendor", "BiosVersion", "BiosMajorRelease", "BiosMinorRelease"},
	{"Manufacturer", "Family", "ProductName", "BiosVendor", "BiosVersion", "BiosMajorRelease", "BiosMinorRelease"},
	{"Manufacturer", "ProductName", "BiosVendor", "BiosVersion", "BiosMajorRelease", "BiosMinorRelease"},
	{"Manufacturer", "Family", "ProductName", "ProductSku", "BaseboardManufacturer", "BaseboardProduct"},
	{"Manufacturer", "Family", "ProductName", "ProductSku"},
	{"Manufacturer", "Family", "ProductName"},
	{"Manufacturer", "ProductSku", "BaseboardManufacturer", "BaseboardProduct"},
	{"Manufacturer", "ProductSku"},
	{"Manufacturer", "ProductName", "BaseboardManufacturer", "BaseboardProduct"},
	{"Manufacturer", "ProductName"},
	{"Manufacturer", "Family", "BaseboardManufacturer", "BaseboardProduct"},
	{"Manufacturer", "Family"},
	{"Manufacturer", "EnclosureKind"},
	{"Manufacturer", "BaseboardManufacturer", "BaseboardProduct"},
	{"Manufacturer"},
}

// Machine is what the board says of itself: SMBIOS's strings, as hardware ids take them.
type Machine map[string]string

// ReadMachine reads the SMBIOS strings below root. Numbers are written as SMBIOS keeps
// them: the firmware's release as two hex digits each, the enclosure kind in hex.
func ReadMachine(root string) Machine {
	m := Machine{}
	read := func(name string) (string, bool) {
		b, err := os.ReadFile(filepath.Join(root, DMI, name))
		if err != nil {
			return "", false
		}
		return strings.Trim(string(b), " \t\n\r\v\f"), true
	}
	for key, file := range map[string]string{
		"Manufacturer": "sys_vendor", "Family": "product_family", "ProductName": "product_name",
		"ProductSku": "product_sku", "BiosVendor": "bios_vendor", "BiosVersion": "bios_version",
		"BaseboardManufacturer": "board_vendor", "BaseboardProduct": "board_name",
	} {
		if v, ok := read(file); ok {
			m[key] = v
		}
	}
	if v, ok := read("chassis_type"); ok {
		if n, err := strconv.ParseUint(v, 10, 8); err == nil {
			m["EnclosureKind"] = strconv.FormatUint(n, 16)
		}
	}
	if v, ok := read("bios_release"); ok {
		major, minor, _ := strings.Cut(v, ".")
		a, err1 := strconv.ParseUint(major, 10, 8)
		b, err2 := strconv.ParseUint(minor, 10, 8)
		if err1 == nil && err2 == nil {
			m["BiosMajorRelease"] = fmt.Sprintf("%02x", a)
			m["BiosMinorRelease"] = fmt.Sprintf("%02x", b)
		}
	}
	return m
}

// HardwareIDs are the machine's hardware ids it has every field of.
func (m Machine) HardwareIDs() []string {
	var out []string
	for _, fields := range chids {
		values := make([]string, 0, len(fields))
		for _, f := range fields {
			v, ok := m[f]
			if !ok {
				break
			}
			values = append(values, v)
		}
		if len(values) == len(fields) {
			out = append(out, hardwareID(strings.Join(values, "&")))
		}
	}
	return out
}

// hwidNamespace is the namespace Windows hashes hardware ids in.
var hwidNamespace = []byte{0x70, 0xff, 0xd8, 0x12, 0x4c, 0x7f, 0x4c, 0x7d, 0, 0, 0, 0, 0, 0, 0, 0}

// hardwareID is the GUID of a line of values: SHA-1 of the namespace and the line in
// UTF-16 little-endian, made a version 5 GUID.
func hardwareID(line string) string {
	h := sha1.New()
	h.Write(hwidNamespace)
	for _, u := range utf16.Encode([]rune(line)) {
		h.Write(binary.LittleEndian.AppendUint16(nil, u))
	}
	b := h.Sum(nil)[:16]
	b[6] = b[6]&0x0f | 0x50
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
