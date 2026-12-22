package settings

import "testing"

func TestSearch(t *testing.T) {
	areas := []Area{
		{ID: "touchpad", Title: "Touchpad", Group: "hardware", GroupTitle: "Hardware", Sections: []Section{
			{ID: "touchpad", Title: "Touchpad", Fields: []Field{{ID: "tap", Title: "Tap to click"}, {ID: "quiet", Title: "Off while typing"}}},
		}},
		{ID: "monitors", Title: "Monitors", Group: "hardware", GroupTitle: "Hardware", Sections: []Section{
			{ID: "screen", Title: "Screen", Fields: []Field{{ID: "brightness", Title: "Brightness", Help: "Of the built-in screen"}}},
		}},
		{ID: "theme", Title: "Theme", Help: "Dark or light windows", Group: "desktop", GroupTitle: "Desktop"},
	}
	for typed, want := range map[string]string{
		"tap cl":  "Tap to click in Hardware › Touchpad",
		"BRIGHT":  "Brightness in Hardware › Monitors › Screen",
		"dark":    "Theme in Desktop",
		"monitor": "Monitors in Hardware",
	} {
		hits := Search(areas, typed)
		if len(hits) == 0 {
			t.Errorf("%q found nothing", typed)
			continue
		}
		if got := hits[0].Title + " in " + hits[0].Where; got != want {
			t.Errorf("%q found %q first, want %q", typed, got, want)
		}
	}
	if hits := Search(areas, "zebra"); len(hits) != 0 {
		t.Errorf("zebra found %v", hits)
	}
	if hits := Search(areas, "  "); hits != nil {
		t.Errorf("nothing typed found %v", hits)
	}
}
