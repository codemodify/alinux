package linux

import "testing"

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
