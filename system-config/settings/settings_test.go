package settings

import "testing"

func TestDevicesChanged(t *testing.T) {
	mice := func(keys ...string) []Section {
		s := Section{ID: "mice", Pick: true}
		for _, k := range keys {
			s.Records = append(s.Records, Record{Key: k, Title: "Mouse " + k})
		}
		return []Section{s, {ID: "plain", Records: []Record{{Key: keys[0]}}}}
	}
	came, went := DevicesChanged(mice("a", "b"), mice("b", "c"))
	if len(came) != 1 || came[0] != "Mouse c" || len(went) != 1 || went[0] != "Mouse a" {
		t.Fatal(came, went)
	}
	if came, went = DevicesChanged(nil, mice("a")); len(came)+len(went) != 0 {
		t.Fatal("a page opened says what was already there", came, went)
	}
}
