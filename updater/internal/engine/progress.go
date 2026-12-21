package engine

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// An installer's screen follows an installation by its steps, not by its log: with
// --progress-fd, system-install writes one JSON object a line to that file, and the
// log stays as it was. installer/install reads them; the two must agree.
//
//	{"steps":[{"id":"disk","title":"Prepare the disk","weight":3},...]}  the plan
//	{"step":"disk"}                                     a step begins; the one before is done
//	{"step":"unpack","done":12,"total":334,"item":"glibc"}   how far a step is
//	{"step":"system","parts":[{"id":"alinux","title":"Base system (alinux)","total":172},...]}
//	{"step":"system","part":"alinux","done":12,"total":172,"item":"glibc"}
//
// The installation's outcome is system-install's exit status.
type progressEvent struct {
	Steps []progressStep `json:"steps,omitempty"`
	Step  string         `json:"step,omitempty"`
	Parts []progressPart `json:"parts,omitempty"`
	Part  string         `json:"part,omitempty"`
	Done  int            `json:"done,omitempty"`
	Total int            `json:"total,omitempty"`
	Item  string         `json:"item,omitempty"`
}

type progressStep struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Weight int    `json:"weight"`
}

type progressPart struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Total int    `json:"total"`
}

// installSteps are a fresh installation's, weighted by the time each one takes.
var installSteps = []progressStep{
	{"disk", "Prepare the disk", 3},
	{"check", "Check the packages", 7},
	{"unpack", "Unpack the packages", 30},
	{"system", "Install the system", 50},
	{"account", "Set up your account", 2},
	{"start", "Make it start", 8},
}

// reporter writes the events; without --progress-fd it writes nothing.
type reporter struct {
	mu   sync.Mutex
	w    io.Writer
	part map[string]string // package name: its part's ID
	done map[string]int
	all  map[string]int
}

var progress = &reporter{}

// openProgress starts reporting to file descriptor fd, which the caller opened.
func openProgress(fd int) error {
	if fd <= 0 {
		return nil
	}
	if fd <= 2 {
		return fmt.Errorf("--progress-fd %d is a standard stream", fd)
	}
	f := os.NewFile(uintptr(fd), "progress")
	if f == nil {
		return fmt.Errorf("--progress-fd %d is not open", fd)
	}
	progress.mu.Lock()
	progress.w = f
	progress.mu.Unlock()
	progress.send(progressEvent{Steps: installSteps})
	return nil
}

func (r *reporter) send(e progressEvent) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.w == nil {
		return
	}
	b, err := json.Marshal(e)
	if err != nil {
		return
	}
	// A screen that stopped reading must not stop the installation.
	_, _ = r.w.Write(append(b, '\n'))
}

// on tells whether a screen follows.
func (r *reporter) on() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.w != nil
}

// step says that step id begins.
func (r *reporter) step(id string) { r.send(progressEvent{Step: id}) }

// count says how far step id is.
func (r *reporter) count(id string, done, total int, item string) {
	r.send(progressEvent{Step: id, Done: done, Total: total, Item: item})
}

// parts names the parts the "system" step installs, each with its packages.
func (r *reporter) parts(parts []progressPart, owner map[string]string) {
	r.mu.Lock()
	r.part, r.done, r.all = owner, map[string]int{}, map[string]int{}
	for _, p := range parts {
		r.all[p.ID] = p.Total
	}
	r.mu.Unlock()
	r.send(progressEvent{Step: "system", Parts: parts})
}

// installed counts a package pacman installed into its part.
func (r *reporter) installed(name string) {
	r.mu.Lock()
	part, ok := r.part[name]
	if ok {
		r.done[part]++
	}
	done, total := r.done[part], r.all[part]
	r.mu.Unlock()
	if ok {
		r.send(progressEvent{Step: "system", Part: part, Done: done, Total: total, Item: name})
	}
}

// archiveName is the package an archive holds: name-version-release-arch.pkg.tar.zst.
func archiveName(archive string) string {
	name := filepath.Base(archive)
	for range 3 {
		if i := strings.LastIndexByte(name, '-'); i > 0 {
			name = name[:i]
		}
	}
	return name
}

// pacmanWatch passes pacman's output on and counts each "installing NAME..." line.
type pacmanWatch struct {
	w    io.Writer
	rest []byte
}

func (p *pacmanWatch) Write(b []byte) (int, error) {
	p.rest = append(p.rest, b...)
	for {
		i := bytes.IndexByte(p.rest, '\n')
		if i < 0 {
			break
		}
		line := strings.TrimSpace(string(p.rest[:i]))
		p.rest = p.rest[i+1:]
		if name, ok := strings.CutPrefix(line, "installing "); ok {
			progress.installed(strings.TrimSuffix(name, "..."))
		}
	}
	return p.w.Write(b)
}

// layerParts are the parts a system is made of, each with the packages it adds to
// the ones before: alinux, then blinux, then the spinoff, then this machine's drivers.
// Every package that is installed belongs to one part; the drivers' part takes what
// the others do not name.
func layerParts(distro Distro, resolve func(seeds []string) ([]string, error), hardware []string) ([]progressPart, map[string]string, error) {
	type layer struct{ id, title, seed string }
	var chain []layer
	for p := distro.Parent; p != ""; p = layers[p] {
		chain = append([]layer{{p, layerTitle(p), p}}, chain...)
	}
	chain = append(chain, layer{distro.ID, layerTitle(distro.ID), distro.ID})
	if distro.Summary != "" {
		chain[len(chain)-1].title = distro.Summary + " (" + distro.Name + ")"
	}
	owner := map[string]string{}
	var parts []progressPart
	var seeds []string
	add := func(id, title string, names []string) {
		n := 0
		for _, name := range names {
			if _, ok := owner[name]; !ok {
				owner[name] = id
				n++
			}
		}
		if n > 0 {
			parts = append(parts, progressPart{id, title, n})
		}
	}
	for _, l := range chain {
		seeds = append(seeds, l.seed)
		names, err := resolve(seeds)
		if err != nil {
			return nil, nil, err
		}
		add(l.id, l.title, names)
	}
	if len(hardware) > 0 {
		names, err := resolve(append(seeds, hardware...))
		if err != nil {
			return nil, nil, err
		}
		add("drivers", "Drivers for this machine", names)
	}
	return parts, owner, nil
}

func layerTitle(id string) string {
	switch id {
	case "alinux":
		return "Base system (alinux)"
	case "blinux":
		return "Safe updates and sandboxes (blinux)"
	}
	return id
}
