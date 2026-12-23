package linux

import (
	"context"
	"fmt"

	. "github.com/codemodify/alinux/system-config/settings"
)

// ownFrames is the option of the desktop's own frames.
const ownFrames = "own"

// frameOptions are the looks windows can be framed in: the desktop's own first, then
// goframework's, as the desktop tells of them.
func frameOptions(looks []frameLook) []Option {
	out := []Option{{Value: ownFrames, Title: "The desktop's own"}}
	for _, l := range looks {
		title := l.Title
		if l.Lineage != "" && l.Year > 0 {
			title = fmt.Sprintf("%s (%s, %d)", l.Title, l.Lineage, l.Year)
		}
		out = append(out, Option{Value: l.Name, Title: title})
	}
	return out
}

// frames is the section of the look of the frames round windows, where the desktop has looks.
func (p look) frames(ctx context.Context, f framer) (Section, bool) {
	looks, err := f.looks(ctx)
	if err != nil || len(looks) == 0 {
		return Section{}, false
	}
	now := ownFrames
	if saved, _ := p.h.wanted(); saved.Frames != nil && saved.Frames.Look != "" {
		now = saved.Frames.Look
	}
	return Section{ID: "frames", Title: "Window frames", Export: true,
		Help:    "The border, title bar and buttons round each window. What is inside is the app's own",
		Fields:  []Field{{ID: "look", Title: "Frames", Kind: Choice, Required: true, Options: frameOptions(looks)}},
		Records: single(Values{"look": now})}, true
}

func (p look) applyFrames(ctx context.Context, c Change) error {
	f, ok := p.d.(framer)
	if !ok || p.d == nil {
		return Errorf("", "this desktop frames windows its own way")
	}
	looks, err := f.looks(ctx)
	if err != nil {
		return err
	}
	name := c.Values["look"]
	if _, known := FindOption(frameOptions(looks), name); !known {
		return Errorf("look", "there is no look %q", name)
	}
	if name == ownFrames {
		name = ""
	}
	return p.h.want(ctx, p.d, c.Replace, wanted{Frames: &frames{Look: name}})
}

// screenFilter is a colour filter over every screen, as the desktop has them.
type screenFilter struct {
	Filter string `json:"filter,omitempty"`
}

// noFilter is the option of colours as they are.
const noFilter = "none"

var colourFilters = Titled(noFilter, "None",
	"grey", "Greys",
	"invert", "Colours turned round",
	"protanopia", "Red weak (protanopia)",
	"deuteranopia", "Green weak (deuteranopia)",
	"tritanopia", "Blue weak (tritanopia)")

// filterSection is the section of the filter, for those who see some colours badly. It
// changes the screen's picture, screenshots and screen sharing not.
func (p look) filterSection() Section {
	now := noFilter
	if saved, _ := p.h.wanted(); saved.Colours != nil && saved.Colours.Filter != "" {
		now = saved.Colours.Filter
	}
	return Section{ID: "colours", Title: "Colour filter", Export: true,
		Help:    "Changes every colour on the screens: greys, colours turned round, or the colours a kind of colour blindness mixes up moved apart",
		Fields:  []Field{{ID: "filter", Title: "Filter", Kind: Choice, Required: true, Options: colourFilters}},
		Records: single(Values{"filter": now})}
}
