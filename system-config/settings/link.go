package settings

import "strings"

// A settings link opens a page of Settings from anywhere: an app, a notice, a
// terminal. It reads settings:PAGE or settings:PAGE/SECTION, as settings:network or
// settings:power/battery, with a page's ID from Layout (or one it had) and a
// section's ID on it.
const LinkScheme = "settings"

// Link is the link to a page, and to a section on it if section is not "".
func Link(page, section string) string {
	if section != "" {
		page += "/" + section
	}
	return LinkScheme + ":" + page
}

// ParseLink reads a settings link, or a page and section written alone (network,
// power/battery), as an interface is given them to open. ok is false for something
// else.
func ParseLink(s string) (page, section string, ok bool) {
	s = strings.TrimPrefix(s, LinkScheme+":")
	s = strings.TrimPrefix(s, "//") // settings://network, as some write links
	page, section, _ = strings.Cut(strings.Trim(s, "/"), "/")
	if page == "" || strings.ContainsAny(page+section, ":/?# ") {
		return "", "", false
	}
	return page, section, true
}
