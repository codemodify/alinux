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
)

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
	if n, err := strconv.ParseUint(s, 0, 32); err == nil {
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
	w, ok := widths[format]
	numbers := strings.Split(s, ".")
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
	return v, nil
}
