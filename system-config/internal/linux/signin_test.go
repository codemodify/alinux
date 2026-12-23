package linux

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/codemodify/alinux/system-config/fingerprint"
	. "github.com/codemodify/alinux/system-config/settings"
	password "goframework.io/auth-password"
)

// Sign-in options: a PIN set twice the same, kept as clinux-lock reads it (a slow hash,
// never the PIN, the person's alone); fingers listed, enrolled and forgotten by system-fingerprint.
func TestSignin(t *testing.T) {
	h, _ := host(t, nil, nil)
	fs := &fakeFingers{reply: fingerprint.Reply{Reader: "Virtual reader", Fingers: []string{"right-index-finger", "left-thumb"}}}
	p := signin{h: h, state: "/home/a/.local/state", fingers: fs}
	sections, _ := p.Read(ctx)
	if v := sections[0].Records[0].Values["state"]; !strings.HasPrefix(v, "None") {
		t.Fatal(v)
	}
	if v := sections[1].Records[0].Values; v["state"] != "right index finger, left thumb" || v["reader"] != "Virtual reader" {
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
	var k struct{ Hash string }
	if json.Unmarshal([]byte(text), &k) != nil || !strings.HasPrefix(k.Hash, "$argon2id$") || strings.Contains(text, "2468") {
		t.Fatal(text)
	}
	h2, _ := password.New(password.Policy{})
	if ok, _, err := h2.Verify(ctx, "2468", k.Hash); !ok || err != nil {
		t.Fatal("the PIN kept is not the one set", err)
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
	if !slices.Equal(fs.calls, []string{"enroll left-thumb", "delete "}) {
		t.Error(fs.calls)
	}

	// A reader found that cannot be used yet, and none at all: the section still shows.
	fs.reply = fingerprint.Reply{Readers: []string{"Synaptics reader 06cb:0123 (not supported yet)"}}
	sections, _ = p.Read(ctx)
	if v := sections[1].Records[0].Values["reader"]; v != "Synaptics reader 06cb:0123 (not supported yet)" || len(sections[1].Actions) != 0 {
		t.Error(sections[1])
	}
	fs.err = fingerprint.ErrNoReader
	sections, _ = p.Read(ctx)
	if v := sections[1].Records[0].Values["reader"]; v != "None on this machine" || len(sections[1].Actions) != 0 {
		t.Error(sections[1])
	}
}

type fakeFingers struct {
	reply fingerprint.Reply
	err   error
	calls []string
}

func (f *fakeFingers) Status(context.Context) (fingerprint.Reply, error) { return f.reply, f.err }
func (f *fakeFingers) Enroll(_ context.Context, finger string, stage func(int, int)) error {
	f.calls = append(f.calls, "enroll "+finger)
	stage(1, 3)
	return nil
}
func (f *fakeFingers) Delete(_ context.Context, finger string) error {
	f.calls = append(f.calls, "delete "+finger)
	return nil
}
