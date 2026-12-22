package settings

import (
	"slices"
	"strings"
	"unicode"
)

// Hit is a setting that fits what was searched for: where it is, and what it is.
type Hit struct {
	Area    string `json:"area"`
	Section string `json:"section,omitempty"`
	// Title is the setting's name, Where the page and the part it is on:
	// "Tap to click", "Touchpad".
	Title string `json:"title"`
	Where string `json:"where"`
	score int
}

// Search finds the settings whose words begin with every word typed, in pages as
// they were read: pages, their parts, their fields and actions. The best come first:
// a name before its help, a page before what is on it.
func Search(areas []Area, typed string) []Hit {
	want := words(typed)
	if len(want) == 0 {
		return nil
	}
	var hits []Hit
	add := func(h Hit, title, help string) {
		switch {
		case fits(want, title):
			h.score = 2
		case fits(want, title+" "+help+" "+h.Where):
			h.score = 1
		default:
			return
		}
		if !slices.ContainsFunc(hits, func(o Hit) bool { return o.Area == h.Area && o.Section == h.Section && o.Title == h.Title }) {
			hits = append(hits, h)
		}
	}
	for _, a := range areas {
		where := a.Title
		if a.GroupTitle != "" && a.GroupTitle != a.Title {
			where = a.GroupTitle + " › " + a.Title
		}
		add(Hit{Area: a.ID, Title: a.Title, Where: a.GroupTitle, score: 0}, a.Title, a.Help)
		for _, s := range a.Sections {
			in := where
			if s.Title != "" && s.Title != a.Title {
				in = where + " › " + s.Title
				add(Hit{Area: a.ID, Section: s.ID, Title: s.Title, Where: where}, s.Title, s.Help)
			}
			for _, f := range s.Fields {
				add(Hit{Area: a.ID, Section: s.ID, Title: f.Title, Where: in}, f.Title, f.Help)
			}
			for _, x := range s.Actions {
				add(Hit{Area: a.ID, Section: s.ID, Title: x.Title, Where: in}, x.Title, x.Help)
			}
		}
	}
	slices.SortStableFunc(hits, func(a, b Hit) int { return b.score - a.score })
	return hits
}

// fits says whether every word wanted begins a word of the text.
func fits(want []string, text string) bool {
	have := words(text)
	for _, w := range want {
		if !slices.ContainsFunc(have, func(h string) bool { return strings.HasPrefix(h, w) }) {
			return false
		}
	}
	return true
}

func words(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}
