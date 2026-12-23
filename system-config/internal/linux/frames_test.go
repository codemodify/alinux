package linux

import (
	"context"
	"strings"
	"testing"

	. "github.com/codemodify/alinux/system-config/settings"
)

// framing is a desktop that frames windows in looks.
type framing struct {
	*fakeDesktop
	all []frameLook
}

func (f framing) looks(context.Context) ([]frameLook, error) { return f.all, nil }

func TestFrames(t *testing.T) {
	d, s := desk(t)
	p := look{h: s.h, d: framing{d, []frameLook{{Name: "win95", Title: "Windows 95", Lineage: "Windows", Year: 1995}, {Name: "aqua", Title: "Aqua"}}}}
	frames := func() Section {
		t.Helper()
		sections, err := p.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range sections {
			if s.ID == "frames" {
				return s
			}
		}
		t.Fatal("no frames section:", sections)
		return Section{}
	}
	s1 := frames()
	if v := s1.Records[0].Values["look"]; v != ownFrames {
		t.Fatalf("the frames are %q at first", v)
	}
	if o, _ := FindOption(s1.Fields[0].Options, "win95"); o.Title != "Windows 95 (Windows, 1995)" {
		t.Errorf("the option is %+v", o)
	}
	if err := apply(t, p, Request{Section: "frames", Values: Values{"look": "win95"}}); err != nil {
		t.Fatal(err)
	}
	if d.saved.Frames == nil || d.saved.Frames.Look != "win95" {
		t.Fatalf("shown %+v", d.saved.Frames)
	}
	if v := frames().Records[0].Values["look"]; v != "win95" {
		t.Fatal("not kept:", v)
	}
	if apply(t, p, Request{Section: "frames", Values: Values{"look": "beos"}}) == nil {
		t.Error("a look the desktop does not have was taken")
	}
	if err := apply(t, p, Request{Section: "frames", Values: Values{"look": ownFrames}}); err != nil {
		t.Fatal(err)
	}
	if d.saved.Frames != nil {
		t.Errorf("the desktop's own frames are saved as %+v", d.saved.Frames)
	}
	// A desktop with no looks has no such section.
	if sections, _ := (look{h: s.h, d: d}).Read(ctx); len(sections) != 4 {
		t.Error("frames without looks:", sections)
	}
}

func TestColourFilter(t *testing.T) {
	d, s := desk(t)
	p := look{h: s.h, d: d}
	if err := apply(t, p, Request{Section: "colours", Values: Values{"filter": "deuteranopia"}}); err != nil {
		t.Fatal(err)
	}
	if d.saved.Colours == nil || d.saved.Colours.Filter != "deuteranopia" {
		t.Fatalf("shown %+v", d.saved.Colours)
	}
	if apply(t, p, Request{Section: "colours", Values: Values{"filter": "sepia"}}) == nil {
		t.Error("a filter there is not was taken")
	}
	if err := apply(t, p, Request{Section: "colours", Values: Values{"filter": noFilter}}); err != nil {
		t.Fatal(err)
	}
	if d.saved.Colours != nil {
		t.Errorf("no filter, yet saved as %+v", d.saved.Colours)
	}
}

// One look for everything: goframework programs' look and the frames together.
func TestEverything(t *testing.T) {
	d, s := desk(t)
	p := look{h: s.h, d: framing{d, []frameLook{{Name: "fluent", Title: "Fluent"}, {Name: "fluent-night", Title: "Fluent night", Dark: true}}}, style: true, config: t.TempDir()}
	find := func() Section {
		sections, _ := p.Read(ctx)
		for _, s := range sections {
			if s.ID == "everything" {
				return s
			}
		}
		t.Fatal("no section")
		return Section{}
	}
	e := find()
	if e.Records[0].Values["look"] != ownFrames || len(e.Fields[0].Options) != 2 {
		t.Fatalf("%+v", e)
	}
	if err := apply(t, p, Request{Section: "everything", Values: Values{"look": "fluent"}}); err != nil {
		t.Fatal(err)
	}
	if d.saved.Frames == nil || d.saved.Frames.Look != "fluent" || !strings.Contains(s.h.read(p.lookFile()), `"fluent"`) {
		t.Fatalf("frames %+v, look.json %s", d.saved.Frames, s.h.read(p.lookFile()))
	}
	if find().Records[0].Values["look"] != "fluent" {
		t.Fatal("not shown as chosen")
	}
	if err := apply(t, p, Request{Section: "style", Values: Values{"style": "dark"}}); err != nil {
		t.Fatal(err)
	}
	if d.saved.Frames == nil || d.saved.Frames.Look != "fluent-night" || find().Records[0].Values["look"] != "fluent" {
		t.Fatalf("dark frames %+v", d.saved.Frames)
	}
	if err := apply(t, p, Request{Section: "everything", Values: Values{"look": ownFrames}}); err != nil {
		t.Fatal(err)
	}
	if d.saved.Frames != nil || !strings.Contains(s.h.read(p.lookFile()), `"breeze6"`) {
		t.Fatal("not back to clinux's own")
	}
}
