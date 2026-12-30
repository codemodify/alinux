package evacuate

import "testing"

func TestUnescapeMount(t *testing.T) {
	for in, want := range map[string]string{
		"/home":                 "/home",
		`/run/media/My\040Disk`: "/run/media/My Disk",
		`/a\134b`:               `/a\b`,
		`/tab\011end`:           "/tab\tend",
		`/short\04`:             `/short\04`,
		`/not\999octal`:         `/not\999octal`,
	} {
		if got := unescapeMount(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

// TestMountpoints finds at least the root, as every process sees it.
func TestMountpoints(t *testing.T) {
	found := false
	for _, p := range mountpoints() {
		found = found || p == "/"
	}
	if !found {
		t.Error("/ is not among the mount points")
	}
}
