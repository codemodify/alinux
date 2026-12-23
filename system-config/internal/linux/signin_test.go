package linux

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	. "github.com/codemodify/alinux/system-config/settings"
)

// Sign-in options: a PIN set twice the same, kept as clinux-lock reads it (a slow hash,
// never the PIN, the person's alone); fingers listed, enrolled and forgotten by fprintd.
func TestSignin(t *testing.T) {
	h, calls := host(t, nil, map[string]string{
		"fprintd-list " + me(): "Fingerprints for user x on Reader (press):\n - #0: right-index-finger\n - #1: left-thumb\n",
	})
	p := signin{h: h, state: "/home/a/.local/state", finger: true}
	sections, _ := p.Read(ctx)
	if v := sections[0].Records[0].Values["state"]; !strings.HasPrefix(v, "None") {
		t.Fatal(v)
	}
	if v := sections[1].Records[0].Values["state"]; v != "right index finger, left thumb" {
		t.Fatal(v)
	}
	if err := apply(t, p, Request{Section: "pin", Action: "set", Values: Values{"pin": "12a4", "again": "12a4"}}); err == nil {
		t.Error("letters in a PIN")
	}
	if err := apply(t, p, Request{Section: "pin", Action: "set", Values: Values{"pin": "2468", "again": "2469"}}); err == nil {
		t.Error("two PINs not the same")
	}
	if err := apply(t, p, Request{Section: "pin", Action: "set", Values: Values{"pin": "2468", "again": "2468"}}); err != nil {
		t.Fatal(err)
	}
	text := h.read(p.pinFile())
	var k struct {
		Salt, Hash []byte
		Rounds     int
	}
	if json.Unmarshal([]byte(text), &k) != nil || len(k.Hash) != 32 || len(k.Salt) != 16 || k.Rounds != pinRounds || strings.Contains(text, "2468") {
		t.Fatal(text)
	}
	sections, _ = p.Read(ctx)
	if !strings.HasPrefix(sections[0].Records[0].Values["state"], "Set") {
		t.Fatal(sections[0].Records[0])
	}
	if err := apply(t, p, Request{Section: "pin", Action: "remove"}); err != nil || p.hasPIN() {
		t.Fatal("not removed", err)
	}
	if err := apply(t, p, Request{Section: "fingers", Action: "enroll", Values: Values{"finger": "left-thumb"}}); err != nil {
		t.Fatal(err)
	}
	if err := apply(t, p, Request{Section: "fingers", Action: "forget"}); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(*calls, "fprintd-enroll -f left-thumb") || !slices.Contains(*calls, "fprintd-delete "+me()) {
		t.Error(*calls)
	}
}
