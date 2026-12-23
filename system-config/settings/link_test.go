package settings

import "testing"

func TestLink(t *testing.T) {
	if l := Link("power", "battery"); l != "settings:power/battery" {
		t.Fatal(l)
	}
	if l := Link("network", ""); l != "settings:network" {
		t.Fatal(l)
	}
	for in, want := range map[string][2]string{
		"settings:power/battery": {"power", "battery"},
		"settings://network":     {"network", ""},
		"network":                {"network", ""},
		"bluetooth/":             {"bluetooth", ""},
	} {
		page, section, ok := ParseLink(in)
		if !ok || page != want[0] || section != want[1] {
			t.Errorf("%s: %q %q %v", in, page, section, ok)
		}
	}
	for _, bad := range []string{"", "settings:", "https://example.com", "a/b/c", "settings:a b"} {
		if _, _, ok := ParseLink(bad); ok {
			t.Errorf("%q is read as a link", bad)
		}
	}
}

// Every related page is one of the layout's, and not the page itself.
func TestRelatedPages(t *testing.T) {
	for _, g := range Layout {
		for _, p := range g.Pages {
			for _, id := range p.Related {
				if _, other, ok := PageOf(id); !ok || other.ID != id || id == p.ID {
					t.Errorf("%s names %q", p.ID, id)
				}
			}
		}
	}
}
