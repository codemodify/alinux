package linux

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	. "github.com/codemodify/alinux/system-config/settings"
)

// health is how the machine is doing, at a glance: what has failed, the room left on
// the disk, errors since it started, the battery's wear, how warm it is. Each says
// plainly whether all is well, and the first line counts what needs a look.
type health struct{ h *Host }

func (health) About() Area {
	return Area{ID: "health", Title: "Health", Help: "How the machine is doing, at a glance"}
}

// Thresholds of what needs a look.
const (
	fullDisk  = 90 // percent used
	wornOut   = 70 // percent of the battery's first capacity left
	hot       = 85 // degrees Celsius
	manyFound = 50 // errors since the start
)

func (p health) Read(ctx context.Context) ([]Section, error) {
	v, worries := Values{}, 0
	worry := func(field string, bad bool, text string) {
		if bad {
			worries++
			text = "Needs a look: " + text
		}
		v[field] = text
	}

	// Services stopped by a failure.
	var failed []struct {
		Unit string `json:"unit"`
	}
	if out, err := p.h.Run(ctx, "", "systemctl", "list-units", "--state=failed", "--output=json"); err == nil {
		json.Unmarshal([]byte(out), &failed)
	}
	var names []string
	for _, f := range failed {
		names = append(names, strings.TrimSuffix(f.Unit, ".service"))
	}
	if len(names) == 0 {
		worry("services", false, "All are running as they should")
	} else {
		worry("services", true, fmt.Sprintf("%d stopped by a failure: %s", len(names), strings.Join(names, ", ")))
	}

	// The room left on the system's disk.
	if out, err := p.h.Run(ctx, "", "df", "--block-size=1", "--output=size,avail", "/"); err == nil {
		lines := strings.Split(strings.TrimSpace(out), "\n")
		if f := strings.Fields(lines[len(lines)-1]); len(f) == 2 {
			all, _ := strconv.ParseInt(f[0], 10, 64)
			left, _ := strconv.ParseInt(f[1], 10, 64)
			if all > 0 {
				used := int(math.Round(float64(all-left) * 100 / float64(all)))
				worry("disk", used >= fullDisk, fmt.Sprintf("%s free of %s (%d%% used)", size(left), size(all), used))
			}
		}
	}

	// Errors written to the journal since the machine started.
	if out, err := p.h.Run(ctx, "", "journalctl", "--priority=err", "--boot", "--output=cat", "--quiet", "--no-pager", "--lines=1000"); err == nil {
		n := 0
		for _, line := range strings.Split(out, "\n") {
			if strings.TrimSpace(line) != "" {
				n++
			}
		}
		switch {
		case n == 0:
			worry("errors", false, "None since it started")
		case n >= 1000:
			worry("errors", true, "1000 or more since it started")
		default:
			worry("errors", n >= manyFound, fmt.Sprintf("%d since it started", n))
		}
	}

	// The battery's wear, if it has one.
	for _, b := range p.h.entries("sys/class/power_supply") {
		if p.h.line(b+"/type") != "Battery" || p.h.line(b+"/scope") == "Device" {
			continue
		}
		for _, pair := range [][2]string{{"energy_full", "energy_full_design"}, {"charge_full", "charge_full_design"}} {
			full, _ := strconv.ParseFloat(p.h.line(b+"/"+pair[0]), 64)
			first, _ := strconv.ParseFloat(p.h.line(b+"/"+pair[1]), 64)
			if full > 0 && first > 0 {
				left := int(math.Round(full * 100 / first))
				worry("battery", left < wornOut, fmt.Sprintf("Holds %d%% of what it held new", left))
				break
			}
		}
		break
	}

	// The warmest place a sensor tells of.
	warmest, where := -1.0, ""
	for _, zone := range p.h.entries("sys/class/thermal") {
		if !strings.HasPrefix(filepath.Base(zone), "thermal_zone") {
			continue
		}
		if milli, err := strconv.ParseFloat(p.h.line(zone+"/temp"), 64); err == nil && milli/1000 > warmest {
			warmest, where = milli/1000, p.h.line(zone+"/type")
		}
	}
	if warmest >= 0 {
		worry("warmth", warmest >= hot, fmt.Sprintf("%.0f °C at its warmest (%s)", warmest, where))
	}

	// Memory in use, and how long it has run.
	total, available := int64(0), int64(0)
	for _, line := range strings.Split(p.h.read("proc/meminfo"), "\n") {
		if f := strings.Fields(line); len(f) > 1 {
			kib, _ := strconv.ParseInt(f[1], 10, 64)
			switch f[0] {
			case "MemTotal:":
				total = kib << 10
			case "MemAvailable:":
				available = kib << 10
			}
		}
	}
	if total > 0 {
		v["memory"] = fmt.Sprintf("%s in use of %s", size(total-available), size(total))
	}
	if f := strings.Fields(p.h.read("proc/uptime")); len(f) > 0 {
		if seconds, err := strconv.ParseFloat(f[0], 64); err == nil {
			v["running"] = "For " + since(time.Duration(seconds)*time.Second)
		}
	}

	switch worries {
	case 0:
		v["summary"] = "All is well"
	case 1:
		v["summary"] = "One thing needs a look"
	default:
		v["summary"] = fmt.Sprintf("%d things need a look", worries)
	}
	fields := []Field{{ID: "summary", Title: "Now", Kind: Text, ReadOnly: true}}
	for _, f := range []struct{ id, title string }{
		{"services", "Services"}, {"disk", "Disk"}, {"errors", "Errors"}, {"battery", "Battery"},
		{"warmth", "Warmth"}, {"memory", "Memory"}, {"running", "Running"},
	} {
		if _, ok := v[f.id]; ok {
			fields = append(fields, Field{ID: f.id, Title: f.title, Kind: Text, ReadOnly: true})
		}
	}
	return []Section{{ID: "health", Title: "Health", Fields: fields, Records: single(v,
		Action{ID: "errors", Title: "The errors", Help: "Those written since the machine started, the newest last", Long: true, Shows: true},
		Action{ID: "log", Title: "Everything since the start", Help: "The machine's whole log since it started: its last 1000 lines", Long: true, Shows: true})}}, nil
}

func (p health) Apply(ctx context.Context, c Change) (*Request, error) {
	args := map[string][]string{
		"errors": {"--priority=err", "--boot", "--lines=300"},
		"log":    {"--boot", "--lines=1000"},
	}[c.Action]
	if args == nil {
		return nil, wrongRequest(c)
	}
	return nil, p.h.Stream(ctx, c.Output, "journalctl", append(args, "--no-pager", "--output=short-iso", "--quiet")...)
}

// since says how long, as people do: "3 days, 4 hours", "2 hours, 5 minutes".
func since(d time.Duration) string {
	days, hours, minutes := int(d.Hours())/24, int(d.Hours())%24, int(d.Minutes())%60
	unit := func(n int, one string) string {
		if n == 1 {
			return "1 " + one
		}
		return strconv.Itoa(n) + " " + one + "s"
	}
	switch {
	case days > 0:
		return unit(days, "day") + ", " + unit(hours, "hour")
	case hours > 0:
		return unit(hours, "hour") + ", " + unit(minutes, "minute")
	}
	return unit(minutes, "minute")
}
