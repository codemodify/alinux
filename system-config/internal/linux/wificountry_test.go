package linux

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWifiCountry(t *testing.T) {
	h := &Host{Root: t.TempDir()}
	write := func(name, content string) {
		t.Helper()
		if err := h.write(name, content, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(zoneTable, "# comment\nUS\t+404251-0740023\tAmerica/New_York\tEastern (most areas)\nDE\t+5230+01322\tEurope/Berlin\n")
	write(countryTable, "# comment\nDE\tGermany\nUS\tUnited States\n")
	if c, country := h.wifiCountry(); c != automatic || country != "" {
		t.Fatalf("no time zone: %q %q", c, country)
	}
	if err := os.Symlink("../usr/share/zoneinfo/America/New_York", h.path("etc/localtime")); err != nil {
		if err = os.MkdirAll(filepath.Dir(h.path("etc/localtime")), 0o755); err == nil {
			err = os.Symlink("../usr/share/zoneinfo/America/New_York", h.path("etc/localtime"))
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if c, country := h.wifiCountry(); c != automatic || country != "US" {
		t.Fatalf("New York: %q %q", c, country)
	}
	os.Remove(h.path("etc/localtime"))
	os.Symlink("/usr/share/zoneinfo/UTC", h.path("etc/localtime"))
	if _, country := h.wifiCountry(); country != "" {
		t.Fatalf("UTC is %q", country)
	}
	write(wifiCountryFile, "DE\n")
	if c, country := h.wifiCountry(); c != "DE" || country != "DE" {
		t.Fatalf("chosen: %q %q", c, country)
	}
	options := h.countryOptions()
	if len(options) != 3 || options[0].Value != automatic || options[1].Value != "DE" || options[2].Title != "United States" {
		t.Fatalf("options %v", options)
	}
	if err := h.setWifiCountry("XX"); err == nil {
		t.Fatal("XX was taken")
	}
}

func TestNetlinkAttributes(t *testing.T) {
	msg := append(make([]byte, 20), attribute(ctrlFamilyName, "nl80211\x00")...)
	msg = append(msg, attribute(ctrlFamilyID, "\x1c\x00")...)
	got := attributes(msg)
	if string(got[ctrlFamilyName]) != "nl80211\x00" || len(got[ctrlFamilyID]) != 2 || got[ctrlFamilyID][0] != 0x1c {
		t.Fatalf("%v", got)
	}
	if len(attribute(nl80211RegAlpha2, "US\x00"))%4 != 0 {
		t.Fatal("not padded")
	}
}
