package linux

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/codemodify/alinux/system-config/names"
	. "github.com/codemodify/alinux/system-config/settings"
)

// speech is the language a person's desktop speaks. The system speaks English always
// (the owner, 2026-12-22), so another language is made for the person alone: glibc's
// locale for it is built into their own folder, and their session is told to use it
// from the next login (LOCPATH, LANG and LANGUAGE, by systemd's environment.d).
type speech struct {
	h      *Host
	config string // XDG_CONFIG_HOME
	data   string // XDG_DATA_HOME
}

const english = "en_US.UTF-8"

func (speech) About() Area {
	return Area{ID: "speech", Title: "Desktop language", Help: "The language of the desktop and its apps"}
}

func (p speech) envFile() string {
	return filepath.Join(p.config, "environment.d", "60-system-config-language.conf")
}
func (p speech) locales() string { return filepath.Join(p.data, "system-config", "locales") }

// supported are the languages glibc can make, in UTF-8.
func (p speech) supported() []string {
	var out []string
	for _, line := range strings.Split(p.h.read("usr/share/i18n/SUPPORTED"), "\n") {
		code, charset, _ := strings.Cut(line, " ")
		if charset == "UTF-8" && strings.HasSuffix(code, ".UTF-8") {
			out = append(out, code)
		}
	}
	if !slices.Contains(out, english) {
		out = append([]string{english}, out...)
	}
	return out
}

func (p speech) current() string {
	for _, line := range strings.Split(p.h.read(p.envFile()), "\n") {
		if v, ok := strings.CutPrefix(line, "LANG="); ok {
			return v
		}
	}
	return english
}

func (p speech) Read(context.Context) ([]Section, error) {
	options := names.Languages(p.h.path("/"), p.supported())
	for i := range options {
		if options[i].Value == english {
			options[i].Title += ", as the system"
		}
	}
	return []Section{{ID: "desktop", Title: "Desktop language", Help: "Used from the next login. The system itself stays in English", Export: true,
		Fields:  []Field{{ID: "language", Title: "Language", Kind: Choice, Required: true, Options: options}},
		Records: single(Values{"language": p.current()})}}, nil
}

func (p speech) Apply(ctx context.Context, c Change) (*Request, error) {
	if c.Section != "desktop" || !c.Changed("language") {
		return nil, nil
	}
	code := c.Values["language"]
	if !slices.Contains(p.supported(), code) {
		return nil, Errorf("language", "%q is not a language this system can speak", code)
	}
	undo := &Request{Area: "speech", Section: "desktop", Values: Values{"language": p.current()}}
	if code == english {
		os.RemoveAll(p.h.path(p.locales()))
		if err := os.Remove(p.h.path(p.envFile())); err != nil && !os.IsNotExist(err) {
			return nil, err
		}
		return undo, nil
	}
	dir := p.locales()
	if err := os.MkdirAll(p.h.path(dir), 0o755); err != nil {
		return nil, err
	}
	// localedef says "warnings" with exit status 1 for many a locale that works.
	out, err := p.h.Run(ctx, "", "localedef", "--quiet", "-i", strings.TrimSuffix(code, ".UTF-8"), "-f", "UTF-8", filepath.Join(dir, code))
	if !p.h.exists(filepath.Join(dir, code, "LC_CTYPE")) && !p.h.exists(filepath.Join(dir, code)) {
		if err == nil {
			err = os.ErrNotExist
		}
		return nil, Errorf("language", "the language could not be made: %v %s", err, strings.TrimSpace(out))
	}
	language, _, _ := strings.Cut(code, ".")
	short, _, _ := strings.Cut(language, "_")
	text := "# Written by system-config: the desktop's language, from the next login.\n" +
		"LOCPATH=" + dir + "\nLANG=" + code + "\nLANGUAGE=" + language + ":" + short + ":en\n"
	return undo, p.h.write(p.envFile(), text, 0o644)
}
