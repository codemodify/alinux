package settings

import (
	"slices"
	"strings"
)

// Command is the system-config command line that makes a change: what a window shows
// under its Apply, so that the same can go in a script. Values are written in the order
// of the section's fields; a secret is written as "-", which the command reads from
// standard input, so that it is never shown, and a file's contents as @FILE.
func Command(area string, s Section, key string, values Values) string {
	what := area + "/" + s.ID
	if key != "" {
		what += "/" + key
	}
	words := []string{"system-config", "set", quote(what)}
	done := map[string]bool{}
	add := func(id, v string) {
		if f, ok := s.Field(id); ok && f.Kind == Secret {
			v = "-"
		} else if ok && f.Kind == File {
			v = "@FILE"
		}
		words = append(words, quote(id+"="+v))
		done[id] = true
	}
	for _, f := range s.Fields {
		if v, ok := values[f.ID]; ok {
			add(f.ID, v)
		}
	}
	var rest []string
	for id := range values {
		if !done[id] {
			rest = append(rest, id)
		}
	}
	slices.Sort(rest)
	for _, id := range rest {
		add(id, values[id])
	}
	return strings.Join(words, " ")
}

// quote writes a word as a shell reads it back the same.
func quote(word string) string {
	plain := word != "" && strings.IndexFunc(word, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("_-./:=,+@%", r))
	}) < 0
	if plain {
		return word
	}
	return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'"
}
