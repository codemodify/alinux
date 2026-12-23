package settings

import "testing"

func TestCommand(t *testing.T) {
	s := Section{ID: "wifi", Fields: []Field{
		{ID: "name", Kind: Text}, {ID: "password", Kind: Secret}, {ID: "auto", Kind: Switch}}}
	got := Command("network", s, "Home", Values{"auto": On, "password": "hunter2", "name": "Bob's place"})
	want := `system-config set network/wifi/Home 'name=Bob'\''s place' password=- auto=on`
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if got := Command("time", Section{ID: "zone"}, "", Values{"zone": "Europe/Paris"}); got != "system-config set time/zone zone=Europe/Paris" {
		t.Error(got)
	}
}
