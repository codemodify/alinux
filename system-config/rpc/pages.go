package rpc

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/codemodify/alinux/system-config/engine"
	"github.com/codemodify/alinux/system-config/settings"
)

// Pages shows the areas of a service as settings.Layout groups them: a page may
// gather sections of several areas, of the machine's and the user's alike. A change
// goes to the area its section is from. An area no page names is shown as it is.
type Pages struct{ Service }

// Approval is that of the service shown.
func (p Pages) Approval(ctx context.Context) (time.Duration, error) { return approval(ctx, p.Service) }

// here are the areas the service has, by ID.
func (p Pages) here(ctx context.Context) (map[string]settings.Area, []settings.Area, error) {
	areas, err := p.Service.Areas(ctx)
	if err != nil {
		return nil, nil, err
	}
	by := map[string]settings.Area{}
	for _, a := range areas {
		by[a.ID] = a
	}
	return by, areas, nil
}

func (p Pages) Areas(ctx context.Context) ([]settings.Area, error) {
	by, areas, err := p.here(ctx)
	if err != nil {
		return nil, err
	}
	var out []settings.Area
	for _, g := range settings.Layout {
		for _, page := range g.Pages {
			if !slices.ContainsFunc(page.From, func(f settings.From) bool { _, ok := by[f.Area]; return ok }) {
				continue
			}
			out = append(out, settings.Area{ID: page.ID, Title: page.Title, Help: page.Help, Group: g.ID, GroupTitle: g.Title,
				Absent: page.Devices && !p.anyDevice(ctx, page.ID)})
		}
	}
	for _, a := range areas {
		if !settings.Placed(a.ID) {
			out = append(out, a)
		}
	}
	return out, nil
}

// anyDevice tells whether a page of devices has one: a section holding a record.
func (p Pages) anyDevice(ctx context.Context, id string) bool {
	a, err := p.Read(ctx, id)
	if err != nil {
		return true // what went wrong shows on the page
	}
	return slices.ContainsFunc(a.Sections, func(s settings.Section) bool { return len(s.Records) > 0 })
}

// page is the page an ID names; false for an area shown as it is. An area's own
// name, as scripts made before the pages use, is that area, as long as the service
// has it: "input" is all of input, while "screens", gone, is the page Monitors.
func (p Pages) page(ctx context.Context, id string) (settings.Group, settings.Page, bool) {
	g, pg, ok := settings.PageOf(id)
	if !ok || pg.ID == id {
		return g, pg, ok
	}
	if by, _, err := p.here(ctx); err == nil {
		if _, own := by[id]; own {
			return settings.Group{}, settings.Page{}, false
		}
	}
	return g, pg, ok
}

// compose makes a page of what its areas hold now. Areas this machine has not are
// left out.
func compose(g settings.Group, pg settings.Page, have map[string]settings.Area) settings.Area {
	out := settings.Area{ID: pg.ID, Title: pg.Title, Help: pg.Help, Group: g.ID, GroupTitle: g.Title}
	for _, id := range pg.Related {
		if _, other, ok := settings.PageOf(id); ok {
			out.Related = append(out.Related, settings.Related{ID: other.ID, Title: other.Title})
		}
	}
	for _, f := range pg.From {
		a, ok := have[f.Area]
		if !ok {
			continue
		}
		for _, s := range a.Sections {
			if f.Shows(s.ID) {
				out.Sections = append(out.Sections, s)
			}
		}
	}
	return out
}

func (p Pages) Read(ctx context.Context, id string) (settings.Area, error) {
	g, pg, ok := p.page(ctx, id)
	if !ok {
		return p.Service.Read(ctx, id)
	}
	by, _, err := p.here(ctx)
	if err != nil {
		return settings.Area{}, err
	}
	have := map[string]settings.Area{}
	for _, f := range pg.From {
		if _, there := by[f.Area]; !there || have[f.Area].ID != "" {
			continue
		}
		a, err := p.Service.Read(ctx, f.Area)
		if err != nil {
			return settings.Area{}, err
		}
		have[f.Area] = a
	}
	return compose(g, pg, have), nil
}

func (p Pages) Watch(ctx context.Context, id string, show func(settings.Area)) error {
	g, pg, ok := p.page(ctx, id)
	if !ok {
		return p.Service.Watch(ctx, id, show)
	}
	by, _, err := p.here(ctx)
	if err != nil {
		return err
	}
	var areas []string
	for _, f := range pg.From {
		if _, there := by[f.Area]; there && !slices.Contains(areas, f.Area) {
			areas = append(areas, f.Area)
		}
	}
	// Each area is watched; the page is shown once all have been heard, and again
	// at each change of one.
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	var mu sync.Mutex
	have := map[string]settings.Area{}
	errs := make(chan error, len(areas))
	for _, a := range areas {
		go func() {
			errs <- p.Service.Watch(ctx, a, func(now settings.Area) {
				mu.Lock()
				defer mu.Unlock()
				have[a] = now
				if len(have) == len(areas) {
					show(compose(g, pg, have))
				}
			})
		}()
	}
	if len(areas) == 0 {
		<-ctx.Done()
		return ctx.Err()
	}
	err = <-errs // the first to end ends the page
	stop()
	for range len(areas) - 1 {
		<-errs
	}
	return err
}

func (p Pages) Apply(ctx context.Context, change settings.Request, progress func(string)) (*engine.Pending, error) {
	if _, pg, ok := p.page(ctx, change.Area); ok {
		if area, found := p.source(ctx, pg, change.Section); found {
			change.Area = area
		}
	}
	return p.Service.Apply(ctx, change, progress)
}

// source is the area of a page that a section is from. A request that names an
// area itself, as scripts made before the pages do, is left as it is.
func (p Pages) source(ctx context.Context, pg settings.Page, section string) (string, bool) {
	var maybe []string
	for _, f := range pg.From {
		if len(f.Sections) > 0 && f.Shows(section) {
			return f.Area, true
		}
		if len(f.Sections) == 0 && f.Shows(section) {
			maybe = append(maybe, f.Area)
		}
	}
	if len(maybe) == 1 {
		return maybe[0], true
	}
	for _, area := range maybe { // several could have it: the one that does
		if a, err := p.Service.Read(ctx, area); err == nil && slices.ContainsFunc(a.Sections, func(s settings.Section) bool { return s.ID == section }) {
			return area, true
		}
	}
	return "", false
}
