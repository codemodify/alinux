package linux

import (
	"cmp"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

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
	if v := p.envValue("LANG"); v != "" {
		return v
	}
	return english
}

// region is the formats chosen apart from the language; "" for the language's own.
func (p speech) region() string { return p.envValue("LC_TIME") }

func (p speech) envValue(name string) string {
	for _, line := range strings.Split(p.h.read(p.envFile()), "\n") {
		if v, ok := strings.CutPrefix(line, name+"="); ok {
			return v
		}
	}
	return ""
}

// formatCategories are the parts of a locale that are a region's: dates, numbers,
// money, paper, measures, addresses, telephone numbers and names.
var formatCategories = []string{"LC_TIME", "LC_NUMERIC", "LC_MONETARY", "LC_PAPER", "LC_MEASUREMENT", "LC_ADDRESS", "LC_TELEPHONE", "LC_NAME"}

// asLanguage is the option of formats as the language has them.
const asLanguage = "language"

func (p speech) Read(context.Context) ([]Section, error) {
	options := names.Languages(p.h.path("/"), p.supported())
	for i := range options {
		if options[i].Value == english {
			options[i].Title += ", as the system"
		}
	}
	regions := append([]Option{{Value: asLanguage, Title: "As the language has them"}}, options...)
	region := cmp.Or(p.region(), asLanguage)
	shown := region
	if shown == asLanguage {
		shown = p.current()
	}
	return []Section{{ID: "desktop", Title: "Desktop language", Help: "Used from the next login. The system itself stays in English", Export: true,
		Fields:  []Field{{ID: "language", Title: "Language", Kind: Choice, Required: true, Options: options}},
		Records: single(Values{"language": p.current()})},
		{ID: "formats", Title: "Formats", Help: "How dates, times, numbers and money are written, and paper and measures, as a country has them. Used from the next login", Export: true,
			Fields: []Field{{ID: "region", Title: "Formats", Kind: Choice, Required: true, Options: regions},
				{ID: "example", Title: "Such as", Kind: Text, ReadOnly: true}},
			Records: single(Values{"region": region, "example": p.example(shown)})}}, nil
}

// example shows a region's formats: a date and a number, as it writes them, from
// glibc's sources for its locale.
func (p speech) example(code string) string {
	base := strings.TrimSuffix(code, ".UTF-8")
	date := localeValue(p.h, base, "LC_TIME", "d_fmt")
	point, group := localeValue(p.h, base, "LC_NUMERIC", "decimal_point"), localeValue(p.h, base, "LC_NUMERIC", "thousands_sep")
	if date == "" || point == "" {
		return ""
	}
	// The last day of the year: its day can not be taken for its month.
	day := time.Date(2026, time.December, 31, 0, 0, 0, 0, time.UTC)
	r := strings.NewReplacer("%d", "31", "%e", "31", "%m", "12", "%Y", "2026", "%y", "26", "%b", "Dec", "%B", "December", "%F", day.Format("2006-01-02"), "%D", "12/31/26")
	return r.Replace(date) + ", 1" + group + "234" + point + "5"
}

// localeValue is a keyword's value in glibc's source of a locale, following "copy" to
// the locale it comes from, with <Uxxxx> written out.
func localeValue(h *Host, base, category, key string) string {
	for range 5 {
		text := h.read(filepath.Join("usr/share/i18n/locales", base))
		in, copied := false, ""
		for _, line := range strings.Split(text, "\n") {
			f := strings.Fields(line)
			switch {
			case len(f) == 0:
			case f[0] == category:
				in = true
			case f[0] == "END" && in:
				in = false
			case in && f[0] == "copy" && len(f) > 1:
				copied = strings.Trim(f[1], `"`)
			case in && f[0] == key && len(f) > 1:
				return unicodeNames(strings.Trim(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), key)), `"`))
			}
		}
		if copied == "" {
			return ""
		}
		base = copied
	}
	return ""
}

// unicodeNames writes out <U0025> as %.
func unicodeNames(s string) string {
	var b strings.Builder
	for len(s) > 0 {
		if len(s) >= 7 && s[0] == '<' && s[1] == 'U' {
			if end := strings.IndexByte(s, '>'); end > 2 {
				if n, err := strconv.ParseUint(s[2:end], 16, 32); err == nil {
					b.WriteRune(rune(n))
					s = s[end+1:]
					continue
				}
			}
		}
		b.WriteByte(s[0])
		s = s[1:]
	}
	return b.String()
}

func (p speech) Apply(ctx context.Context, c Change) (*Request, error) {
	language, region := p.current(), p.region()
	switch {
	case c.Section == "desktop" && c.Changed("language"):
		language = c.Values["language"]
	case c.Section == "formats" && c.Changed("region"):
		region = c.Values["region"]
		if region == asLanguage {
			region = ""
		}
	default:
		return nil, nil
	}
	for field, code := range map[string]string{"language": language, "region": region} {
		if code != "" && !slices.Contains(p.supported(), code) {
			return nil, Errorf(field, "%q is not a language this system can speak", code)
		}
	}
	undo := &Request{Area: "speech", Section: c.Section, Values: Values{"language": p.current(), "region": cmp.Or(p.region(), asLanguage)}}
	if language == english && region == "" {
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
	for field, code := range map[string]string{"language": language, "region": region} {
		if code == "" { // English too: glibc looks only in LOCPATH once it is set
			continue
		}
		// localedef says "warnings" with exit status 1 for many a locale that works.
		out, err := p.h.Run(ctx, "", "localedef", "--quiet", "-i", strings.TrimSuffix(code, ".UTF-8"), "-f", "UTF-8", filepath.Join(dir, code))
		if !p.h.exists(filepath.Join(dir, code, "LC_CTYPE")) && !p.h.exists(filepath.Join(dir, code)) {
			if err == nil {
				err = os.ErrNotExist
			}
			return nil, Errorf(field, "the language could not be made: %v %s", err, strings.TrimSpace(out))
		}
	}
	text := "# Written by system-config: the desktop's language and formats, from the next login.\nLOCPATH=" + dir + "\n"
	code, _, _ := strings.Cut(language, ".")
	short, _, _ := strings.Cut(code, "_")
	text += "LANG=" + language + "\nLANGUAGE=" + code + ":" + short + ":en\n"
	for _, category := range formatCategories {
		if region != "" {
			text += category + "=" + region + "\n"
		}
	}
	return undo, p.h.write(p.envFile(), text, 0o644)
}
