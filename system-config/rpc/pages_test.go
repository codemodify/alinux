package rpc

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/codemodify/alinux/system-config/engine"
	"github.com/codemodify/alinux/system-config/settings"
)

// plain is an area of a few sections, a value each, that says what was changed.
type plain struct {
	id       string
	sections []string
	mu       *sync.Mutex
	changed  *[]string
}

func (p plain) About() settings.Area { return settings.Area{ID: p.id, Title: p.id} }
func (p plain) Read(context.Context) ([]settings.Section, error) {
	var out []settings.Section
	for _, s := range p.sections {
		out = append(out, settings.Section{ID: s, Title: s, Fields: []settings.Field{{ID: "v", Title: "V", Kind: settings.Text}},
			Records: []settings.Record{{Values: settings.Values{"v": "x"}}}})
	}
	return out, nil
}
func (p plain) Apply(_ context.Context, c settings.Change) (*settings.Request, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	*p.changed = append(*p.changed, p.id+"/"+c.Section)
	return nil, nil
}

func TestPages(t *testing.T) {
	var mu sync.Mutex
	var changed []string
	part := func(id string, sections ...string) plain { return plain{id, sections, &mu, &changed} }
	machine, err := engine.New(t.TempDir(), part("power", "power", "screen"), part("language", "language"), part("extra", "x"))
	if err != nil {
		t.Fatal(err)
	}
	user, err := engine.New(t.TempDir(), part("input", "keys", "languages"), part("peripherals", "keyboards", "mice", "touchpads"), part("screens", "screens", "lock"))
	if err != nil {
		t.Fatal(err)
	}
	p := Pages{Both{Machine: Local{Engine: machine}, User: Local{Engine: user}}}
	ctx := context.Background()

	areas, err := p.Areas(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, a := range areas {
		ids = append(ids, a.Group+":"+a.ID)
	}
	// Pages of devices stay when there is none: they say so.
	want := []string{"hardware:keyboard", "hardware:mouse", "hardware:touchpad", "hardware:touchscreen", "hardware:tablet", "hardware:controllers", "hardware:monitors", "hardware:power", "desktop:cursor", "desktop:lock", "desktop:accessibility", "desktop:language", ":extra"}
	if !slices.Equal(ids, want) {
		t.Fatalf("pages %v, want %v", ids, want)
	}
	// Those of devices there are none of are marked, for an interface to leave out.
	for _, a := range areas {
		if absent := a.ID == "touchscreen" || a.ID == "tablet" || a.ID == "controllers"; a.Absent != absent {
			t.Errorf("%s is absent: %v", a.ID, a.Absent)
		}
	}

	sections := func(a settings.Area) string {
		var s []string
		for _, x := range a.Sections {
			s = append(s, x.ID)
		}
		return strings.Join(s, " ")
	}
	for id, want := range map[string]string{"monitors": "screens screen", "screens": "screens lock", "input": "keys languages", "peripherals": "keyboards mice touchpads", "keyboard": "keyboards keys", "power": "power", "language": "languages language", "extra": "x"} {
		a, err := p.Read(ctx, id)
		if err != nil {
			t.Fatal(id, err)
		}
		if got := sections(a); got != want {
			t.Errorf("%s shows %q, want %q", id, got, want)
		}
	}

	for _, r := range []settings.Request{
		{Area: "monitors", Section: "screen"},
		{Area: "power", Section: "screen"}, // as a script made before the pages asks
		{Area: "language", Section: "languages"},
		{Area: "keyboard", Section: "keys"},
		{Area: "extra", Section: "x"},
	} {
		r.Values = settings.Values{"v": "y"}
		if _, err := p.Apply(ctx, r, nil); err != nil {
			t.Fatal(r, err)
		}
	}
	if want := []string{"power/screen", "power/screen", "input/languages", "input/keys", "extra/x"}; !slices.Equal(changed, want) {
		t.Errorf("changed %v, want %v", changed, want)
	}

	shown := make(chan settings.Area, 4)
	wctx, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- p.Watch(wctx, "monitors", func(a settings.Area) { shown <- a }) }()
	select {
	case a := <-shown:
		if got := sections(a); got != "screens screen" || a.Title != "Monitors" || a.GroupTitle != "This Machine" {
			t.Errorf("watched %q %q %q", a.Title, a.GroupTitle, got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the page was not shown")
	}
	stop()
	<-done
}
