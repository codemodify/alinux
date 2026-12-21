package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/codemodify/alinux/installer/install"
	"github.com/codemodify/alinux/system-config/settings"
	ui "goframework.io/terminal-ui"
	"goframework.io/terminal-ui/uitest"
)

type fake struct {
	layout    string
	installed settings.Values
	fail      bool
	restarted bool
}

func (*fake) Choices() (install.Choices, error) {
	return install.Choices{Disks: settings.Titled("/dev/vda", "/dev/vda  64 GB  Virtual"), Keyboards: settings.Options("de", "fr", "us"),
		Languages: settings.Options("C.UTF-8", "en_US.UTF-8"), Zones: settings.Options("Europe/Paris", "UTC")}, nil
}
func (f *fake) Keyboard(l string) error { f.layout = l; return nil }
func (f *fake) Install(_ context.Context, v settings.Values, output func(string), event func(install.Event)) error {
	for _, line := range []string{
		`{"steps":[{"id":"disk","title":"Prepare disk","weight":3},{"id":"os","title":"Install OS"},{"id":"packages","title":"Verify + unpack packages","weight":37,"parent":"os"},{"id":"system","weight":50,"parent":"os"},{"id":"account","title":"Set up account","weight":2,"parent":"os"},{"id":"boot","title":"Set up boot","weight":8,"parent":"os"},{"id":"done","title":"Done"}]}`,
		`{"step":"disk"}`,
		`{"step":"packages","done":3,"total":3,"item":"glibc"}`,
		`{"step":"system","parts":[{"id":"alinux","title":"Base system (alinux)","total":2},{"id":"blinux","title":"Sandboxes (blinux)","total":1}]}`,
		`{"step":"system","part":"alinux","done":2,"total":2,"item":"glibc"}`,
	} {
		e, _ := install.ParseEvent([]byte(line))
		event(e)
	}
	// As mkfs writes it: in pieces, stepping back over its counter.
	output("Writing inode tables:   0/444\b\b\b\b\b\b\b")
	output("       \b\b\b\b\b\b\bdone\n")
	f.installed = v
	if f.fail {
		return errors.New("disk error")
	}
	return nil
}
func (f *fake) Restart() error { f.restarted = true; return nil }

func see(t *testing.T, d *uitest.Driver, text string) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !strings.Contains(d.Screen(), text); d.Settle() {
		if time.Now().After(deadline) {
			t.Fatalf("the screen does not show %q:\n%s", text, d.Screen())
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func fill(t *testing.T, f *fake) *uitest.Driver {
	w := &window{machine: f, distro: install.ReadDistro("")}
	// The size of a plain text console.
	d := uitest.NewDriver(t, uitest.Size(80, 25), uitest.WithOptions(ui.Options{}))
	w.app = d.App
	w.start()
	d.Start(w.root)
	see(t, d, "Keyboard")
	t.Log("\n" + d.Screen())
	d.Press("left") // us to fr
	d.Press("tab", "tab", "tab", "tab")
	// The fields start with the account "user" and the password 1.
	d.Press("ctrl+u")
	d.Type("ann")
	d.Press("tab", "ctrl+u")
	d.Type("secret")
	d.Press("tab", "ctrl+u")
	d.Type("other")
	d.Press("ctrl+s")
	see(t, d, "he passwords differ")
	if f.installed != nil {
		t.Fatal("installed with a wrong password")
	}
	d.Press("ctrl+u")
	d.Type("secret")
	d.Press("ctrl+s")
	see(t, d, "Erase this disk?")
	t.Log("\n" + d.Screen())
	return d
}

func TestInstall(t *testing.T) {
	f := &fake{}
	d := fill(t, f)
	d.Press("enter") // the safe answer
	d.Settle()
	if f.installed != nil {
		t.Fatal("Enter alone erased the disk")
	}
	d.Press("ctrl+s")
	see(t, d, "Erase this disk?")
	d.Press("tab", "enter")
	see(t, d, "Restart now")
	if strings.Contains(d.Screen(), "inode") {
		t.Fatal("the log shows without Details")
	}
	if f.installed["disk"] != "/dev/vda" || f.installed["user"] != "ann" || f.installed["password"] != "secret" || f.installed["keyboard"] != "fr" || f.layout != "fr" || f.installed["language"] != "en_US.UTF-8" || f.installed["encrypt"] == settings.On { // alinux does not encrypt, and does not ask
		t.Fatal(f.installed, f.layout)
	}
	d.Press("enter")
	d.Settle()
	if !f.restarted {
		t.Fatal("not restarted")
	}
}

func TestFailure(t *testing.T) {
	f := &fake{fail: true}
	d := fill(t, f)
	d.Press("tab", "enter")
	see(t, d, "you can try again")
	see(t, d, "at \"Sandboxes (blinux)\"")
	// The log opens by itself, behind the message.
	d.Press("enter")
	see(t, d, "Writing inode tables: done")
	d.Press("escape") // closes the details
	see(t, d, "× Install OS")
	see(t, d, "√ Verify + unpack packages")
	see(t, d, "√ Base system (alinux)")
	see(t, d, "× Sandboxes (blinux)")
	see(t, d, "· Set up boot")
	see(t, d, "√ Prepare disk")
	t.Log("\n" + d.Screen())
	if f.restarted {
		t.Fatal("restarted")
	}
}
