package linux

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"

	. "github.com/codemodify/alinux/system-config/settings"
)

// apps is the front of system-sandbox: each user's own sandboxes.
type apps struct{ h *Host }

func (apps) About() Area {
	return Area{ID: "apps", Title: "Apps", Help: "Each app runs in a place of its own, and reaches only what you allow"}
}

// addApp begins the action that installs an app with a ready-made profile.
const addApp = "add-"

// access that a new sandbox may have, in the tool's words, and whether it starts on: as
// the tool's default (the owner, 2026-12-17). Each can be turned on or off.
var access = []struct{ word, title, start string }{
	{"screen", "May use the screen", On}, {"graphics", "May use graphics acceleration", On},
	{"internet", "May use the internet", On}, {"local", "May use the local network", On},
	{"sound", "May play sound", On}, {"microphone", "May use the microphone", On},
	{"camera", "May use the camera", ""},
	{"notifications", "May show notifications", ""},
	{"downloads", "May use the Downloads folder", On}, {"documents", "May use the Documents folder", ""},
	{"pictures", "May use the Pictures folder", ""}, {"music", "May use the Music folder", ""}, {"videos", "May use the Videos folder", ""},
}

// accessFields are the switches for a new sandbox's access.
func accessFields() []Field {
	var out []Field
	for _, a := range access {
		out = append(out, Field{ID: a.word, Title: a.title, Kind: Switch, Default: a.start})
	}
	return out
}

// accessArgs gives the tool the access that was chosen: nothing when it was not
// spoken of, so the tool's default holds.
func accessArgs(values Values) []string {
	said, words := false, []string{}
	for _, a := range access {
		value, ok := values[a.word]
		said = said || ok
		if value == On {
			words = append(words, a.word)
		}
	}
	if !said {
		return nil
	}
	if len(words) == 0 {
		return []string{"--access", "none"}
	}
	return []string{"--access", strings.Join(words, ",")}
}

const sandboxTool = "system-sandbox"

// grants by field, as the tool names them.
var grants = []struct{ field, name, title, help string }{
	{"screen", "wayland", "Screen", ""},
	{"sound", "audio", "Sound", "Playing sound"},
	{"microphone", "microphone", "Microphone", "Recording, of the microphone and of what other apps play"},
	{"camera", "camera", "Camera", "Pictures and video from the cameras"},
	{"graphics", "gpu", "Graphics acceleration", ""},
	{"notifications", "notifications", "Notifications", ""},
}

func (p apps) Read(ctx context.Context) ([]Section, error) {
	out, err := p.h.Run(ctx, "", sandboxTool, "list")
	if err != nil {
		return nil, err
	}
	packages := Field{ID: "packages", Title: "Packages", Help: "Arch package names. Separate several with spaces", Kind: Text, Required: true}
	running := Field{ID: "running", Title: "Running", Kind: Switch, ReadOnly: true}
	// Permissions: what each sandbox may reach. Install: what is in each, and new ones.
	access := Section{ID: "access", Title: "What each sandbox may reach", Help: "Stop a sandbox's apps to change it: they keep the access they started with", List: true, Fields: []Field{
		running,
		{ID: "network", Title: "Network", Kind: Choice, Required: true, Options: Titled("offline", "None", "internet", "Internet",
			"internet,local", "Internet and the local network", "internet,local,host", "Everything, this machine included")}}}
	for _, g := range grants {
		access.Fields = append(access.Fields, Field{ID: g.field, Title: g.title, Help: g.help, Kind: Switch})
	}
	access.Fields = append(access.Fields, Field{ID: "folders", Title: "Folders", Kind: Text, ReadOnly: true})
	install := Section{ID: "install", Title: "Installed apps", List: true, Fields: []Field{
		running,
		{ID: "system", Title: "Part of the system", Help: "Installed and updated with the system", Kind: Switch, ReadOnly: true}}}
	// The access an app needs is shown and approved once, here.
	ready, err := p.h.Run(ctx, "", sandboxTool, "apps")
	if err != nil {
		return nil, err
	}
	present := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		name, _, _ := strings.Cut(line, " ")
		present[name] = true
	}
	for _, line := range strings.Split(ready, "\n") {
		f := strings.Split(line, "\t")
		switch {
		case len(f) < 3 || present[f[0]]:
		case len(f) == 4 && f[3] == "system":
			install.Actions = append(install.Actions, Action{ID: addApp + f[0], Title: "Give " + f[1] + " a sandbox", Long: true,
				Confirm: f[1] + " is part of the system. It may use: " + f[2] + ". You can change this later."})
		default:
			install.Actions = append(install.Actions, Action{ID: addApp + f[0], Title: "Install " + f[1], Long: true,
				Confirm: "Install " + f[1] + " from Arch? It may use: " + f[2] + ". You can change this later."})
		}
	}
	other := Action{ID: "add", Title: "Install another app", Long: true, Fields: []Field{
		{ID: "name", Title: "Arch package", Kind: Text, Required: true}}}
	other.Fields = append(other.Fields, accessFields()...)
	install.Actions = append(install.Actions, other, Action{ID: "new", Title: "Create an empty sandbox", Long: true,
		Fields: append([]Field{{ID: "name", Title: "Name", Kind: Text, Required: true}}, accessFields()...)})
	for _, line := range strings.Split(out, "\n") {
		name, _, _ := strings.Cut(line, " ")
		if name == "" {
			continue
		}
		r, err := p.sandbox(ctx, name)
		if err != nil {
			r = Record{Values: Values{"folders": "unreadable: " + err.Error()}}
		}
		if r.Key = name; r.Title == "" {
			r.Title = name
		}
		var stop []Action
		if r.Values["running"] == On {
			stop = []Action{{ID: "stop", Title: "Stop its apps"}}
		}
		reach := r
		reach.Values = Values{"running": r.Values["running"], "network": r.Values["network"], "folders": r.Values["folders"]}
		for _, g := range grants {
			reach.Values[g.field] = r.Values[g.field]
		}
		reach.Actions = append([]Action{
			{ID: "share", Title: "Share a folder", Fields: []Field{
				{ID: "folder", Title: "Folder", Help: "Appears in the sandbox under /mnt", Kind: Text, Required: true},
				{ID: "write", Title: "Apps may change it", Kind: Switch}}},
			{ID: "unshare", Title: "Stop sharing a folder", Fields: []Field{{ID: "folder", Title: "Folder", Kind: Text, Required: true}}},
		}, stop...)
		access.Records = append(access.Records, reach)
		in := r
		in.Values = Values{"running": r.Values["running"], "system": r.Values["system"]}
		in.Actions = nil
		if r.Values["system"] != On { // a system app's software comes and goes with the system
			in.Actions = []Action{
				{ID: "install", Title: "Install apps", Long: true, Fields: []Field{packages}},
				{ID: "uninstall", Title: "Remove apps", Long: true, Fields: []Field{packages}},
				{ID: "update", Title: "Update its apps", Long: true},
			}
		}
		in.Actions = append(append(in.Actions, stop...), Action{ID: "delete", Title: "Delete", Long: true,
			Confirm: "Delete the sandbox " + name + " with its apps and all data inside? This can not be undone."})
		install.Records = append(install.Records, in)
	}
	if len(install.Records) > 1 {
		install.Actions = append(install.Actions, Action{ID: "update", Title: "Update all", Long: true})
	}
	return append([]Section{access, install}, privacy(access.Records)...), nil
}

// privacy is the same access by what is reached: which apps may use the microphone, the
// camera and your folders, as Windows and macOS show it.
func privacy(sandboxes []Record) []Section {
	note := "Apps outside a sandbox, the system's own as Terminal and Files, reach all you can"
	var out []Section
	for _, kind := range []struct{ field, title, none string }{
		{"microphone", "Microphone", "No app in a sandbox yet."},
		{"camera", "Camera", "No app in a sandbox yet."},
	} {
		s := Section{ID: "privacy-" + kind.field, Title: kind.title, Help: note, List: true, Each: true, None: kind.none,
			Fields: []Field{{ID: "allowed", Title: "May use it", Kind: Switch}, {ID: "running", Title: "Running", Kind: Switch, ReadOnly: true}}}
		for _, r := range sandboxes {
			s.Records = append(s.Records, Record{Key: r.Key, Title: r.Title, Values: Values{"allowed": r.Values[kind.field], "running": r.Values["running"]}})
		}
		out = append(out, s)
	}
	files := Section{ID: "privacy-files", Title: "Your folders", Help: note, List: true, None: "No app in a sandbox yet.",
		Fields: []Field{{ID: "folders", Title: "Folders", Kind: Text, ReadOnly: true}, {ID: "running", Title: "Running", Kind: Switch, ReadOnly: true}}}
	for _, r := range sandboxes {
		folders := r.Values["folders"]
		if folders == "" {
			folders = "None"
		}
		files.Records = append(files.Records, Record{Key: r.Key, Title: r.Title, Values: Values{"folders": folders, "running": r.Values["running"]},
			Actions: slices.DeleteFunc(slices.Clone(r.Actions), func(a Action) bool { return a.ID != "share" && a.ID != "unshare" })})
	}
	location := Section{ID: "privacy-location", Title: "Location", List: true,
		None: "No app can know where this machine is: it has no location service."}
	return append(out, files, location)
}

type sandboxStatus struct {
	Permissions map[string]json.RawMessage `json:"permissions"`
	System      bool                       `json:"system"`
	App         struct {
		Title string `json:"title"`
	} `json:"app"`
}

func (p apps) sandbox(ctx context.Context, name string) (Record, error) {
	out, err := p.h.Run(ctx, "", sandboxTool, "status", name)
	if err != nil {
		return Record{}, err
	}
	// The permissions, then the running units, or a sentence that there are none.
	var status sandboxStatus
	in := json.NewDecoder(strings.NewReader(out))
	if err = in.Decode(&status); err != nil {
		return Record{}, err
	}
	rest := out[in.InputOffset():]
	v := Values{"running": SwitchValue(!strings.Contains(rest, "No running")), "system": SwitchValue(status.System)}
	var network string
	_ = json.Unmarshal(status.Permissions["network"], &network)
	v["network"] = network
	for _, g := range grants {
		var on bool
		_ = json.Unmarshal(status.Permissions[g.name], &on)
		v[g.field] = SwitchValue(on)
	}
	var folders []struct {
		Source string `json:"source"`
		Write  bool   `json:"write"`
	}
	_ = json.Unmarshal(status.Permissions["folders"], &folders)
	var names []string
	for _, f := range folders {
		mode := " (read only)"
		if f.Write {
			mode = ""
		}
		names = append(names, f.Source+mode)
	}
	v["folders"] = strings.Join(names, ", ")
	return Record{Title: status.App.Title, Values: v}, nil
}

func (p apps) Apply(ctx context.Context, c Change) (*Request, error) {
	// The questions this tool asks were asked by the interface.
	run := func(args ...string) error {
		return p.h.Stream(ctx, c.Output, sandboxTool, append([]string{"--yes"}, args...)...)
	}
	for _, id := range []string{"name", "packages"} {
		for _, word := range strings.Fields(c.Values[id]) {
			if strings.HasPrefix(word, "-") {
				return nil, Errorf(id, "%q is not a name", word)
			}
		}
	}
	changesAccess := c.Action == "" || c.Action == "share" || c.Action == "unshare"
	if changesAccess && c.Before["running"] == On {
		return nil, Errorf("", "stop the apps in %s first; they keep the access they started with", c.Key)
	}
	if app, ok := strings.CutPrefix(c.Action, addApp); ok {
		return nil, run("add", app)
	}
	packages := strings.Fields(c.Values["packages"])
	folder := filepath.Clean(c.Values["folder"])
	target := "/mnt/" + filepath.Base(folder)
	switch c.Action {
	case "add":
		return nil, run(append([]string{"add", c.Values["name"]}, accessArgs(c.Values)...)...)
	case "new":
		return nil, run(append([]string{"new", c.Values["name"]}, accessArgs(c.Values)...)...)
	case "install":
		return nil, run(append([]string{"install", c.Key}, packages...)...)
	case "uninstall":
		return nil, run(append([]string{"remove", c.Key}, packages...)...)
	case "update":
		if c.Key == "" {
			return nil, run("update", "--all")
		}
		return nil, run("update", c.Key)
	case "stop", "delete":
		return nil, run(map[string]string{"stop": "stop", "delete": "del"}[c.Action], c.Key)
	case "share":
		if !filepath.IsAbs(folder) {
			return nil, Errorf("folder", "write the folder's full path, such as /home/me/Documents")
		}
		args := []string{"grant", c.Key, "folder", folder, target}
		if c.Values["write"] == On {
			args = append(args, "--write")
		}
		return &Request{Area: "apps", Section: "access", Key: c.Key, Action: "unshare", Values: Values{"folder": folder}}, run(args...)
	case "unshare":
		return nil, run("revoke", c.Key, "folder", folder)
	}
	if kind, ok := strings.CutPrefix(c.Section, "privacy-"); ok && c.Action == "" {
		i := slices.IndexFunc(grants, func(g struct{ field, name, title, help string }) bool { return g.field == kind })
		if i < 0 || !c.Changed("allowed") {
			return nil, wrongRequest(c)
		}
		change := "revoke"
		if c.Values["allowed"] == On {
			change = "grant"
		}
		return nil, run(change, c.Key, grants[i].name)
	}
	if c.Changed("network") {
		if err := run("network", c.Key, c.Values["network"]); err != nil {
			return nil, err
		}
	}
	for _, g := range grants {
		if c.Changed(g.field) {
			change := "revoke"
			if c.Values[g.field] == On {
				change = "grant"
			}
			if err := run(change, c.Key, g.name); err != nil {
				return nil, err
			}
		}
	}
	return nil, nil
}
