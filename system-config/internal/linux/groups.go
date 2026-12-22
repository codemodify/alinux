package linux

import (
	"context"
	"slices"
	"strconv"
	"strings"

	. "github.com/codemodify/alinux/system-config/settings"
)

// groups are the groups people make, to share files and access among users. The
// system's own groups are left out; administrators (wheel) are kept on the Users page.
type groups struct{ h *Host }

func (groups) About() Area {
	return Area{ID: "groups", Title: "Groups", Help: "Groups of users, to share files and access among them"}
}

// people are the users who log in, by name, and the group each has as its own.
func (p groups) people() (names []string, own map[string]bool) {
	own = map[string]bool{}
	for _, line := range strings.Split(p.h.read("etc/passwd"), "\n") {
		f := strings.Split(line, ":")
		if len(f) != 7 {
			continue
		}
		if uid, err := strconv.Atoi(f[2]); err == nil && uid >= 1000 && uid < 60000 {
			names = append(names, f[0])
			own[f[3]] = true
		}
	}
	return names, own
}

func (p groups) Read(context.Context) ([]Section, error) {
	_, own := p.people()
	members := Field{ID: "members", Title: "Members", Help: "User names, separated by spaces", Kind: Text}
	s := Section{ID: "groups", Title: "Groups", List: true, Export: true, Add: "add", KeyField: "name",
		Fields: []Field{members, {ID: "own", Title: "A user's own group", Kind: Switch, ReadOnly: true}},
		Actions: []Action{{ID: "add", Title: "Add a group", Fields: []Field{
			{ID: "name", Title: "Group name", Help: "Lowercase letters, digits, _ and -", Kind: Text, Required: true}, members}}}}
	for _, line := range strings.Split(p.h.read("etc/group"), "\n") {
		f := strings.Split(line, ":")
		if len(f) != 4 {
			continue
		}
		if gid, err := strconv.Atoi(f[2]); err != nil || gid < 1000 || gid >= 60000 {
			continue
		}
		r := Record{Key: f[0], Title: f[0], Values: Values{"members": strings.Join(strings.FieldsFunc(f[3], func(r rune) bool { return r == ',' }), " "),
			"own": SwitchValue(own[f[2]])}}
		if !own[f[2]] {
			r.Actions = []Action{{ID: "remove", Title: "Remove", Confirm: "Remove the group " + f[0] + "? Its members stay."}}
		}
		s.Records = append(s.Records, r)
	}
	return []Section{s}, nil
}

// members checks the names typed against the users there are.
func (p groups) members(typed string) ([]string, error) {
	people, _ := p.people()
	names := strings.Fields(strings.ReplaceAll(typed, ",", " "))
	for _, n := range names {
		if !slices.Contains(people, n) {
			return nil, Errorf("members", "there is no user called %q", n)
		}
	}
	slices.Sort(names)
	return slices.Compact(names), nil
}

func (p groups) Apply(ctx context.Context, c Change) (*Request, error) {
	run := func(name string, args ...string) error {
		_, err := p.h.Run(ctx, "", name, args...)
		return err
	}
	switch c.Action {
	case "add":
		name := c.Values["name"]
		if !validUser.MatchString(name) {
			return nil, Errorf("name", "a group name starts with a lowercase letter and has lowercase letters, digits, _ and -")
		}
		members, err := p.members(c.Values["members"])
		if err != nil {
			return nil, err
		}
		if err := run("groupadd", name); err != nil {
			return nil, err
		}
		if len(members) > 0 {
			if err := run("gpasswd", "--members", strings.Join(members, ","), name); err != nil {
				_ = run("groupdel", name)
				return nil, err
			}
		}
		return &Request{Area: "groups", Section: "groups", Key: name, Action: "remove"}, nil
	case "remove":
		if c.Before["own"] == On {
			return nil, Errorf("", "%s is a user's own group; it goes with the user", c.Key)
		}
		return nil, run("groupdel", c.Key)
	}
	if c.Changed("members") {
		members, err := p.members(c.Values["members"])
		if err != nil {
			return nil, err
		}
		return nil, run("gpasswd", "--members", strings.Join(members, ","), c.Key)
	}
	return nil, nil
}
