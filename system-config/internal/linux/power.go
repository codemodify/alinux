package linux

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"

	. "github.com/codemodify/alinux/system-config/settings"
)

// power is the battery, the screen's brightness, and when the machine sleeps.
type power struct {
	h *Host
	// hibernates tells that the machine has the tool that makes room for it.
	hibernates bool
}

func (power) About() Area {
	return Area{ID: "power", Title: "Power", Help: "Battery, brightness, sleep, restart"}
}

const logindFile = "etc/systemd/logind.conf.d/50-system-config.conf"

// keys of logind.conf by field, with logind's own defaults.
var logindKeys = []struct{ field, key, standard string }{
	{"lid", "HandleLidSwitch", "suspend"},
	{"button", "HandlePowerKey", "poweroff"},
}

func (p power) number(name string) float64 {
	n, _ := strconv.ParseFloat(strings.TrimSpace(p.h.read(name)), 64)
	return n
}

func (p power) backlight() string {
	if all := p.h.entries("sys/class/backlight"); len(all) > 0 {
		return all[0]
	}
	return ""
}

func (p power) Read(ctx context.Context) ([]Section, error) {
	does := Titled("suspend", "Sleep", "poweroff", "Turn off", "ignore", "Do nothing")
	var disk diskState
	if p.hibernates {
		var err error
		if disk, err = p.h.diskState(ctx); err != nil {
			return nil, err
		}
	}
	if disk.Hibernation {
		does = append(does, Titled("hibernate", "Hibernate", "suspend-then-hibernate", "Sleep, and hibernate later")...)
	}
	s := Section{ID: "power", Title: "Power", Export: true, Actions: []Action{
		{ID: "sleep", Title: "Sleep now"},
		{ID: "restart", Title: "Restart", Confirm: "Restart the machine now?"},
		{ID: "off", Title: "Turn off", Confirm: "Turn the machine off now?"}}}
	v := Values{}
	saved := map[string]string{}
	for _, line := range strings.Split(p.h.read(logindFile), "\n") {
		if key, value, ok := strings.Cut(line, "="); ok {
			saved[key] = value
		}
	}
	for i, k := range logindKeys {
		titles := []string{"When the lid closes", "When the power button is pressed"}
		s.Fields = append(s.Fields, Field{ID: k.field, Title: titles[i], Kind: Choice, Required: true, Options: does})
		v[k.field] = k.standard
		if saved[k.key] != "" {
			v[k.field] = saved[k.key]
		}
	}
	if disk.Hibernation {
		s.Actions = slices.Insert(s.Actions, 1, Action{ID: "hibernate", Title: "Hibernate now"})
	}
	s.Records = single(v)
	out := []Section{s}
	if p.hibernates {
		out = append(out, Section{ID: "hibernation", Title: "Hibernation", Fields: []Field{{ID: "on", Title: "Allow hibernation", Kind: Switch,
			Help: fmt.Sprintf("Turns the machine off and brings your open programs back at the next start. Takes %d GB of the disk", disk.Needs>>30)}},
			Records: single(Values{"on": SwitchValue(disk.Hibernation)})})
	}
	out = append(out, p.batteries()...)
	if light := p.backlight(); light != "" {
		if most := p.number(light + "/max_brightness"); most > 0 {
			percent := math.Round(p.number(light+"/brightness") * 100 / most)
			out = append(out, Section{ID: "screen", Title: "Screen", Fields: []Field{{ID: "brightness", Title: "Brightness", Kind: Number, Unit: "%", Min: 1, Max: 100, Required: true, Slide: true}},
				Actions: []Action{{ID: "brighter", Title: "Brighter"}, {ID: "darker", Title: "Darker"}},
				Records: single(Values{"brightness": strconv.Itoa(int(max(percent, 1)))})})
		}
	}
	return out, nil
}

func (p power) Apply(ctx context.Context, c Change) (*Request, error) {
	if c.Section == "screen" && (c.Action == "brighter" || c.Action == "darker") {
		// The keys' steps: a twentieth of the range, never quite dark.
		light := p.backlight()
		most := p.number(light + "/max_brightness")
		if light == "" || most <= 0 {
			return nil, wrongRequest(c)
		}
		step := math.Max(1, math.Round(most/20))
		if c.Action == "darker" {
			step = -step
		}
		raw := math.Min(most, math.Max(1, p.number(light+"/brightness")+step))
		return nil, os.WriteFile(p.h.path(light+"/brightness"), []byte(strconv.Itoa(int(raw))), 0o644)
	}
	if c.Action != "" {
		command := map[string]string{"sleep": "suspend", "hibernate": "hibernate", "restart": "reboot", "off": "poweroff"}[c.Action]
		_, err := p.h.Run(ctx, "", "systemctl", command)
		return nil, err
	}
	if c.Section == "hibernation" {
		if c.Values["on"] != On && strings.Contains(p.h.read(logindFile), "hibernate") {
			return nil, Errorf("on", "the lid or the power button still hibernates; choose something else there first")
		}
		_, err := p.h.Run(ctx, "", diskTool, "disk", "hibernation", c.Values["on"])
		return nil, err
	}
	if c.Section == "protection" {
		return nil, p.protect(ctx, c)
	}
	if c.Section == "screen" {
		light := p.backlight()
		percent, err := strconv.ParseFloat(c.Values["brightness"], 64)
		if err != nil || light == "" {
			return nil, wrongRequest(c)
		}
		raw := max(1, math.Round(percent*p.number(light+"/max_brightness")/100))
		return nil, os.WriteFile(p.h.path(light+"/brightness"), []byte(strconv.Itoa(int(raw))), 0o644)
	}
	text := generated + "[Login]\n"
	for _, k := range logindKeys {
		text += fmt.Sprintf("%s=%s\n", k.key, c.Values[k.field])
	}
	if err := p.h.writeOwned(logindFile, text, c.Replace); err != nil {
		return nil, err
	}
	_, err := p.h.Run(ctx, "", "systemctl", "reload", "systemd-logind.service")
	return nil, err
}

// batteryFile keeps the charge limits, written again at each start: most machines
// forget them when they turn off.
const batteryFile = "etc/tmpfiles.d/system-config-battery.conf"

// batteries tells of every battery, the machine's and those of mice, headsets and
// game controllers; and where the machine's can be kept from charging full, as
// keeps it longer, the limits.
func (p power) batteries() []Section {
	list := Section{ID: "batteries", Title: "Batteries", List: true, Each: true, None: "No battery: this machine runs on mains power.", Fields: []Field{
		{ID: "kind", Title: "Of", Kind: Text, ReadOnly: true},
		{ID: "level", Title: "Charge", Kind: Text, ReadOnly: true},
		{ID: "state", Title: "State", Kind: Text, ReadOnly: true},
		{ID: "health", Title: "Health", Help: "What it holds full, of what it held new", Kind: Text, ReadOnly: true},
		{ID: "limit", Title: "Charges up to", Kind: Text, ReadOnly: true},
	}}
	var own string
	for _, b := range p.h.entries("sys/class/power_supply") {
		if p.h.line(b+"/type") != "Battery" {
			continue
		}
		device := p.h.line(b+"/scope") == "Device"
		v := Values{"kind": "This machine", "state": strings.ToLower(p.h.line(b + "/status"))}
		if device {
			v["kind"] = "A device"
		} else if own == "" {
			own = b
		}
		if level := p.h.line(b + "/capacity"); level != "" {
			v["level"] = level + "%"
		} else {
			v["level"] = p.h.line(b + "/capacity_level") // Full, High, Normal, Low, Critical
		}
		for _, pair := range [][2]string{{"energy_full", "energy_full_design"}, {"charge_full", "charge_full_design"}} {
			if full, new := p.number(b+"/"+pair[0]), p.number(b+"/"+pair[1]); full > 0 && new > 0 {
				v["health"] = strconv.Itoa(int(math.Round(full*100/new))) + "%"
				break
			}
		}
		if end := p.h.line(b + "/charge_control_end_threshold"); end != "" && end != "100" {
			v["limit"] = end + "%"
		}
		title := strings.TrimSpace(p.h.line(b+"/manufacturer") + " " + p.h.line(b+"/model_name"))
		if title == "" {
			title = filepath.Base(b)
		}
		r := Record{Key: filepath.Base(b), Title: title, Values: v}
		for _, f := range []string{"health", "limit", "state"} {
			if v[f] == "" {
				r.Lacks = append(r.Lacks, f)
			}
		}
		list.Records = append(list.Records, r)
	}
	sort.SliceStable(list.Records, func(i, j int) bool { return list.Records[i].Values["kind"] > list.Records[j].Values["kind"] })
	out := []Section{list}
	if own == "" || !p.h.exists(own+"/charge_control_end_threshold") {
		return out
	}
	end := p.h.line(own + "/charge_control_end_threshold")
	protection := Section{ID: "protection", Title: "Battery protection", Help: "A battery kept from charging full lasts more years. You may need to plug the power in again for a change to be seen",
		Fields: []Field{
			{ID: "on", Title: "Limit the charge", Kind: Switch},
			{ID: "stop", Title: "Stop charging at", Kind: Number, Unit: "%", Min: 50, Max: 100, Required: true},
			{ID: "start", Title: "Start charging once below", Kind: Number, Unit: "%", Min: 0, Max: 95, Required: true},
		}}
	r := Record{Values: Values{"on": SwitchValue(end != "" && end != "100"), "stop": cmp.Or(end, "100"), "start": p.h.line(own + "/charge_control_start_threshold")},
		Defaults: Values{"on": Off}}
	if !p.h.exists(own + "/charge_control_start_threshold") {
		r.Lacks = []string{"start"}
	}
	if r.Values["on"] == Off {
		r.Values["stop"] = "80" // where a limit starts, when one is set
		if r.Has("start") {
			r.Values["start"] = "75"
		}
	}
	protection.Records = []Record{r}
	return append(out, protection)
}

// protect sets the charge limits of the machine's battery now, and at every start.
func (p power) protect(ctx context.Context, c Change) error {
	own := ""
	for _, b := range p.h.entries("sys/class/power_supply") {
		if p.h.line(b+"/type") == "Battery" && p.h.line(b+"/scope") != "Device" && p.h.exists(b+"/charge_control_end_threshold") {
			own = b
			break
		}
	}
	if own == "" {
		return Errorf("", "this machine's battery can not be limited")
	}
	stop, start := "100", "0"
	if c.Values["on"] == On {
		stop, start = c.Values["stop"], cmp.Or(c.Values["start"], "0")
		if mustInt(start) >= mustInt(stop) {
			return Errorf("start", "charging must start below where it stops")
		}
	}
	has := p.h.exists(own + "/charge_control_start_threshold")
	write := func(name, v string) error {
		return os.WriteFile(p.h.path(own+"/"+name), []byte(v), 0o644)
	}
	// The start goes first when it falls, the stop first when it rises: the kernel
	// refuses a start above the stop.
	var err error
	if has && mustInt(start) < mustInt(p.h.line(own+"/charge_control_start_threshold")) {
		err = errors.Join(write("charge_control_start_threshold", start), write("charge_control_end_threshold", stop))
	} else if has {
		err = errors.Join(write("charge_control_end_threshold", stop), write("charge_control_start_threshold", start))
	} else {
		err = write("charge_control_end_threshold", stop)
	}
	if err != nil {
		return err
	}
	if c.Values["on"] != On {
		if err := os.Remove(p.h.path(batteryFile)); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	text := generated + fmt.Sprintf("w /%s/charge_control_end_threshold - - - - %s\n", own, stop)
	if has {
		text += fmt.Sprintf("w /%s/charge_control_start_threshold - - - - %s\n", own, start)
	}
	return p.h.writeOwned(batteryFile, text, c.Replace)
}

func mustInt(s string) int { n, _ := strconv.Atoi(s); return n }
