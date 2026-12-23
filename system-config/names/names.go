// Package names gives languages and keyboards the names people know, in place of
// codes such as en_US.UTF-8 and us. It reads what the system already has: glibc's
// locale sources and the keyboard layouts' list. A code it finds no name for is shown
// as it is.
package names

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"

	"github.com/codemodify/alinux/system-config/settings"
)

// Where the names are, under a root ("/" on a running system).
const (
	localeSources = "usr/share/i18n/locales"
	layoutList    = "usr/share/X11/xkb/rules/base.lst"
)

// Languages are the locales, named by their language: "American English". Where two
// share a language, the country tells them apart: "German (Austria)".
func Languages(root string, codes []string) []settings.Option {
	type about struct{ language, territory string }
	found := make([]about, len(codes))
	count := map[string]int{}
	for i, code := range codes {
		if code == "C.UTF-8" || code == "C" || code == "POSIX" {
			found[i] = about{language: "Plain English, with no country's formats"}
			continue
		}
		base := code
		if at := strings.IndexAny(base, ".@"); at > 0 {
			base = base[:at]
		}
		found[i] = about{
			language:  identification(filepath.Join(root, localeSources, base), "language"),
			territory: identification(filepath.Join(root, localeSources, base), "territory"),
		}
		count[found[i].language]++
	}
	options := make([]settings.Option, len(codes))
	for i, code := range codes {
		title := found[i].language
		if title != "" && count[title] > 1 && found[i].territory != "" {
			title += " (" + found[i].territory + ")"
		}
		options[i] = settings.Option{Value: code, Title: title}
	}
	return options
}

// identification reads a field of a locale source's LC_IDENTIFICATION, such as
// language "American English".
func identification(path, field string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	lines := bufio.NewScanner(f)
	for lines.Scan() {
		key, value, ok := strings.Cut(strings.TrimSpace(lines.Text()), " ")
		if ok && key == field {
			value = strings.Trim(strings.TrimSpace(value), `"`)
			if strings.ContainsAny(value, "<>%") { // an escape such as <U00E9>: the code is shown
				return ""
			}
			return value
		}
	}
	return ""
}

// Keyboards are the console's keymaps, named as the keyboard layouts that have the
// same code: "us" is "English (US)". A keymap of its own, such as de-latin1, keeps its
// code.
func Keyboards(root string, codes []string) []settings.Option {
	known := layouts(filepath.Join(root, layoutList))
	options := make([]settings.Option, len(codes))
	for i, code := range codes {
		options[i] = settings.Option{Value: code, Title: known[code]}
	}
	return options
}

// KeyboardModels are the kinds of keyboard that the desktop's keymaps know, by name:
// "pc105" is "Generic 105-key PC". They are in the list's order, the usual ones first.
func KeyboardModels(root string) []settings.Option {
	var options []settings.Option
	for _, p := range part(filepath.Join(root, layoutList), "model") {
		options = append(options, settings.Option{Value: p[0], Title: p[1]})
	}
	return options
}

// layouts reads the "! layout" part of the layouts' list: code, then name.
func layouts(path string) map[string]string {
	known := map[string]string{}
	for _, p := range part(path, "layout") {
		known[p[0]] = p[1]
	}
	return known
}

// part reads a part of the layouts' list, as "! model": each line a code, then its name.
func part(path, name string) [][2]string {
	var out [][2]string
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	in := false
	lines := bufio.NewScanner(f)
	for lines.Scan() {
		line := lines.Text()
		if strings.HasPrefix(line, "!") {
			in = strings.TrimSpace(line) == "! "+name
			continue
		}
		if fields := strings.Fields(line); in && len(fields) > 1 {
			out = append(out, [2]string{fields[0], strings.Join(fields[1:], " ")})
		}
	}
	return out
}
