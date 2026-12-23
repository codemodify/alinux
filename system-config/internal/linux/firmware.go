package linux

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	. "github.com/codemodify/alinux/system-config/settings"
)

// firmware is the front of fwupd: the parts of the machine whose firmware can be updated
// (the board's UEFI, disks, docks, keyboards...), what they run, and new versions from
// the vendors (LVFS). fwupd does the work; this page only shows it and asks it.
type firmware struct{ h *Host }

const fwupdTool = "fwupdmgr"

func (firmware) About() Area {
	return Area{ID: "firmware", Title: "Firmware", Help: "Updates from the makers of the machine's parts"}
}

// fwDevice is what fwupdmgr says of a part, as JSON.
type fwDevice struct {
	Name     string      `json:"Name"`
	DeviceId string      `json:"DeviceId"`
	Vendor   string      `json:"Vendor"`
	Version  string      `json:"Version"`
	Summary  string      `json:"Summary"`
	Flags    []string    `json:"Flags"`
	Releases []fwRelease `json:"Releases"`
}

type fwRelease struct {
	Version string `json:"Version"`
	Summary string `json:"Summary"`
}

// devices reads one of fwupdmgr's lists. With nothing to list, it ends with an error and
// says so; that is no error here.
func (p firmware) devices(ctx context.Context, args ...string) ([]fwDevice, error) {
	out, err := p.h.Run(ctx, "", fwupdTool, append(args, "--json")...)
	var list struct {
		Devices []fwDevice `json:"Devices"`
	}
	if json.Unmarshal([]byte(out), &list) != nil {
		if err != nil && !strings.Contains(strings.ToLower(out+err.Error()), "no ") {
			return nil, err
		}
		return nil, nil
	}
	return list.Devices, nil
}

func (p firmware) Read(ctx context.Context) ([]Section, error) {
	all, err := p.devices(ctx, "get-devices")
	if err != nil {
		return nil, err
	}
	newer, _ := p.devices(ctx, "get-updates")
	s := Section{ID: "devices", Title: "Parts with firmware", List: true,
		Help: "New versions come from the makers through the Linux Vendor Firmware Service. Some are installed at the next restart",
		None: "No part of this machine has firmware that can be updated from here",
		Fields: []Field{
			{ID: "vendor", Title: "Made by", Kind: Text, ReadOnly: true},
			{ID: "version", Title: "Version", Kind: Text, ReadOnly: true},
			{ID: "update", Title: "Update", Kind: Text, ReadOnly: true},
		},
		Actions: []Action{{ID: "refresh", Title: "Look for updates", Long: true, Help: "Asks the makers' service what is new"}}}
	for _, d := range all {
		if !slices.Contains(d.Flags, "updatable") {
			continue
		}
		update, actions := "Up to date", []Action(nil)
		for _, n := range newer {
			if n.DeviceId == d.DeviceId && len(n.Releases) > 0 {
				r := n.Releases[0]
				update = r.Version
				if r.Summary != "" {
					update += ": " + r.Summary
				}
				actions = []Action{{ID: "update", Title: "Update to " + r.Version, Long: true,
					Confirm: "Install version " + r.Version + " on " + d.Name + "? Keep the machine on power until it is done; it may restart to finish."}}
			}
		}
		s.Records = append(s.Records, Record{Key: d.DeviceId, Title: d.Name, Actions: actions,
			Values: Values{"vendor": d.Vendor, "version": d.Version, "update": update}})
	}
	return []Section{s}, nil
}

func (p firmware) Apply(ctx context.Context, c Change) (*Request, error) {
	switch c.Section + "/" + c.Action {
	case "devices/refresh":
		return nil, p.h.Stream(ctx, c.Output, fwupdTool, "refresh", "--force", "--assume-yes")
	case "devices/update":
		all, err := p.devices(ctx, "get-devices")
		if err != nil {
			return nil, err
		}
		if !slices.ContainsFunc(all, func(d fwDevice) bool { return d.DeviceId == c.Key }) {
			return nil, wrongRequest(c)
		}
		return nil, p.h.Stream(ctx, c.Output, fwupdTool, "update", c.Key, "--assume-yes", "--no-reboot-check")
	}
	return nil, wrongRequest(c)
}
