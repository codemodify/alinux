package linux

import (
	"testing"

	"goframework.io/vfs"
)

func TestLowSpace(t *testing.T) {
	const g = int64(1e9)
	for _, c := range []struct {
		total, free int64
		was, want   bool
	}{
		{100 * g, 50 * g, false, false},
		{100 * g, 4 * g, false, true},     // under 5%
		{100 * g, 6 * g, false, false},    // between: fine while it was fine
		{100 * g, 6 * g, true, true},      // and still low while it was low
		{100 * g, 8 * g, true, false},     // fine again above 7%
		{10 * g, g * 9 / 10, false, true}, // under 1 GiB on a small disk
		{0, 0, false, false},              // nothing known
	} {
		if got := lowSpace(vfs.Usage{Total: c.total, Available: c.free}, c.was); got != c.want {
			t.Errorf("%d of %d free, was low %v: low %v, want %v", c.free, c.total, c.was, got, c.want)
		}
	}
	if got := SpaceText(vfs.Usage{Total: 51 * g, Available: 1200e6}); got != "1.2 GB free of 51 GB" {
		t.Errorf("SpaceText: %q", got)
	}
	if got := SpaceText(vfs.Usage{Total: 54 * g, Available: 300e6}); got != "300 MB free of 54 GB" {
		t.Errorf("SpaceText: %q", got)
	}
	if got := SpaceText(vfs.Usage{Total: 54 * g}); got != "nothing free of 54 GB" {
		t.Errorf("SpaceText: %q", got)
	}
}
