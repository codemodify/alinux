package linux

import (
	"io"
	"slices"
	"testing"

	. "github.com/codemodify/alinux/system-config/settings"
)

func TestMonoSound(t *testing.T) {
	h, calls := host(t, nil, map[string]string{"wpctl settings " + monoSetting: "Value: true (Saved: true)\n"})
	p := sound{h}
	if !p.mono(ctx) {
		t.Error("mono is on, yet read as off")
	}
	if _, err := p.Apply(ctx, Change{Request: Request{Area: "sound", Section: "hearing", Values: Values{"mono": Off}}, Output: io.Discard}); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(*calls, "wpctl settings --save "+monoSetting+" false") {
		t.Error("not saved:", *calls)
	}
	h2, _ := host(t, nil, map[string]string{"wpctl settings " + monoSetting: "Value: false\n"})
	if (sound{h2}).mono(ctx) {
		t.Error("mono is off, yet read as on")
	}
}
