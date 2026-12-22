package linux

import (
	"context"
	"strings"

	. "github.com/codemodify/alinux/system-config/settings"
)

// defaults are the apps that open links and files of each kind. They are kept where every
// desktop keeps them, the person's mimeapps.list; clinux's opener (xdg-mime) finds the
// apps installed, sandboxed ones among them, and writes the choice.
type defaults struct{ h *Host }

const opener = "clinux-open"

// kinds of things to open: the field, its title, and the types the app is chosen for,
// the first the one that says which apps can.
var kinds = []struct {
	field, title string
	types        []string
}{
	{"browser", "Web browser", []string{"x-scheme-handler/https", "x-scheme-handler/http", "text/html"}},
	{"mail", "Mail", []string{"x-scheme-handler/mailto"}},
	{"files", "Folders", []string{"inode/directory"}},
	{"pictures", "Pictures", []string{"image/png", "image/jpeg", "image/gif", "image/webp", "image/svg+xml"}},
	{"music", "Music", []string{"audio/mpeg", "audio/flac", "audio/ogg", "audio/x-wav", "audio/mp4"}},
	{"videos", "Videos", []string{"video/mp4", "video/x-matroska", "video/webm", "video/quicktime"}},
	{"text", "Text", []string{"text/plain"}},
	{"pdf", "PDF documents", []string{"application/pdf"}},
}

func (defaults) About() Area {
	return Area{ID: "defaults", Title: "Default apps", Help: "The apps that open links and files of each kind"}
}

// openers are the apps that open the type, as the opener lists them.
func (p defaults) openers(ctx context.Context, t string) []Option {
	out, _ := p.h.Run(ctx, "", opener, "mime", "query", "apps", t)
	var options []Option
	for _, line := range strings.Split(out, "\n") {
		if id, name, ok := strings.Cut(strings.TrimSpace(line), "\t"); ok && id != "" {
			options = append(options, Option{Value: id, Title: name})
		}
	}
	return options
}

func (p defaults) Read(ctx context.Context) ([]Section, error) {
	s := Section{ID: "apps", Title: "Default apps", Help: "Kinds with no app installed for them are not shown; App Katalog has more", Export: true}
	values := Values{}
	for _, k := range kinds {
		options := p.openers(ctx, k.types[0])
		if len(options) == 0 {
			continue
		}
		s.Fields = append(s.Fields, Field{ID: k.field, Title: k.title, Kind: Choice, Required: true, Options: options})
		now, _ := p.h.Run(ctx, "", opener, "mime", "query", "default", k.types[0])
		values[k.field] = strings.TrimSpace(now)
	}
	s.Records = single(values)
	return []Section{s}, nil
}

func (p defaults) Apply(ctx context.Context, c Change) (*Request, error) {
	if c.Section != "apps" {
		return nil, wrongRequest(c)
	}
	for _, k := range kinds {
		id, ok := c.Values[k.field]
		if !ok || id == "" {
			continue
		}
		now, _ := p.h.Run(ctx, "", opener, "mime", "query", "default", k.types[0])
		if strings.TrimSpace(now) == id {
			continue
		}
		if _, ok := FindOption(p.openers(ctx, k.types[0]), id); !ok {
			return nil, Errorf(k.field, "this app is not installed")
		}
		if _, err := p.h.Run(ctx, "", opener, append([]string{"mime", "default", id}, k.types...)...); err != nil {
			return nil, err
		}
	}
	return nil, nil
}
