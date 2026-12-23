package firmware

import (
	"fmt"
	"strconv"
	"strings"
)

// The firmware says a version as one 32-bit number; the makers write it as text in one of
// these forms (LVFS's version formats). FormatVersion and ParseVersion go between them.
const (
	Plain   = "plain"   // 1234
	Pair    = "pair"    // 16.16 bits
	Triplet = "triplet" // 8.8.16 bits
	Quad    = "quad"    // 8.8.8.8 bits
	BCD     = "bcd"     // 0x0102 -> 1.2, in binary-coded decimal
	Hex     = "hex"     // 0x0000abcd
	Number  = "number"  // the same as plain

	DellBIOS    = "dell-bios"     // 8.8.8 bits, the low three bytes
	DellBIOSMSB = "dell-bios-msb" // 8.8.8 bits, the high three bytes
	Surface     = "surface"       // 8.16.8 bits
)

// shifted are dotted forms that leave bits out: each number's width and where the form starts.
var shifted = map[string]struct {
	widths []uint
	low    uint // the bits below the last number
}{
	DellBIOS: {[]uint{8, 8, 8}, 0}, DellBIOSMSB: {[]uint{8, 8, 8}, 8}, Surface: {[]uint{8, 16, 8}, 0},
}

// KnownFormat says whether versions of format can be read here; a release in another is
// left out, as it could not be compared with what a part runs.
func KnownFormat(format string) bool {
	_, dotted := widths[format]
	_, short := shifted[format]
	return dotted || short || format == Plain || format == Number || format == BCD || format == Hex || format == ""
}

// widths are the bits of each number of a dotted form, from the left.
var widths = map[string][]uint{Pair: {16, 16}, Triplet: {8, 8, 16}, Quad: {8, 8, 8, 8}}

// FormatVersion writes v as format says; an unknown format is written plain.
func FormatVersion(v uint32, format string) string {
	switch format {
	case Hex:
		return fmt.Sprintf("0x%08x", v)
	case BCD:
		return fmt.Sprintf("%x.%x", (v>>8)&0xff, v&0xff)
	}
	if sh, ok := shifted[format]; ok {
		var parts []string
		shift := sh.low
		for _, bits := range sh.widths {
			shift += bits
		}
		for _, bits := range sh.widths {
			shift -= bits
			parts = append(parts, strconv.FormatUint(uint64(v>>shift)&(1<<bits-1), 10))
		}
		return strings.Join(parts, ".")
	}
	w, ok := widths[format]
	if !ok {
		return strconv.FormatUint(uint64(v), 10)
	}
	var parts []string
	shift := uint(32)
	for _, bits := range w {
		shift -= bits
		parts = append(parts, strconv.FormatUint(uint64(v>>shift)&(1<<bits-1), 10))
	}
	return strings.Join(parts, ".")
}

// ParseVersion reads a maker's version text as the firmware's number. A plain number is
// taken as it is, whatever the format, as LVFS also writes UEFI versions that way.
func ParseVersion(s, format string) (uint32, error) {
	if h, ok := strings.CutPrefix(strings.ToLower(s), "0x"); ok {
		n, err := strconv.ParseUint(h, 16, 32)
		return uint32(n), err
	}
	if n, err := strconv.ParseUint(s, 10, 32); err == nil {
		return uint32(n), nil
	}
	if format == BCD {
		major, minor, ok := strings.Cut(s, ".")
		a, err1 := strconv.ParseUint(major, 16, 8)
		b, err2 := strconv.ParseUint(minor, 16, 8)
		if !ok || err1 != nil || err2 != nil {
			return 0, fmt.Errorf("version %q is not %s", s, format)
		}
		return uint32(a<<8 | b), nil
	}
	numbers := strings.Split(s, ".")
	if format == "" { // none given: the form goes by the count of numbers
		format = map[int]string{2: Pair, 3: Triplet, 4: Quad}[len(numbers)]
	}
	w, ok := widths[format]
	low := uint(0)
	if sh, short := shifted[format]; short {
		w, low, ok = sh.widths, sh.low, true
	}
	if !ok || len(numbers) != len(w) {
		return 0, fmt.Errorf("version %q is not %s", s, format)
	}
	var v uint32
	for i, bits := range w {
		n, err := strconv.ParseUint(numbers[i], 10, int(bits))
		if err != nil {
			return 0, fmt.Errorf("version %q is not %s", s, format)
		}
		v = v<<bits | uint32(n)
	}
	return v << low, nil
}
