package linux

import (
	"context"
	"strings"

	"github.com/codemodify/alinux/system-config/firmware"
	. "github.com/codemodify/alinux/system-config/settings"
)

// firmwarePage shows the parts of the machine whose firmware UEFI can update (its
// table, ESRT), what they run, how their last update went and what is new; system-firmware
// looks for updates (LVFS, signed) and installs them as capsules for the next start.
type firmwarePage struct{ h *Host }

const firmwareTool = "system-firmware"

func (firmwarePage) About() Area {
	return Area{ID: "firmware", Title: "Firmware", Help: "Updates from the makers of the machine and its parts"}
}

func (p firmwarePage) Read(context.Context) ([]Section, error) {
	parts, err := firmware.Parts(p.h.path("/"))
	if err != nil {
		return nil, err
	}
	found, _ := firmware.LoadFound(p.h.path("/"))
	s := Section{ID: "devices", Title: "Parts with firmware", List: true,
		Help: "New versions come from the makers through the Linux Vendor Firmware Service, signed. The firmware installs them at the next restart",
		None: "This machine's firmware tells of no part it can update",
		Fields: []Field{
			{ID: "kind", Title: "What", Kind: Text, ReadOnly: true},
			{ID: "version", Title: "Version", Kind: Text, ReadOnly: true},
			{ID: "update", Title: "Update", Kind: Text, ReadOnly: true},
			{ID: "last", Title: "Last update", Kind: Text, ReadOnly: true},
		},
		Actions: []Action{{ID: "refresh", Title: "Look for updates", Long: true, Help: "Asks the makers' service what is new"}}}
	for _, part := range parts {
		last := "None yet"
		if part.LastVersion != 0 {
			last = part.LastStatus.String() + ", version " + firmware.FormatVersion(part.LastVersion, firmware.Plain)
		}
		title, version, update := strings.ToUpper(part.Class), firmware.FormatVersion(part.Version, firmware.Plain), "Not looked for yet"
		var actions []Action
		if name, ok := found.Known[part.Class]; ok {
			title, update = name, "Up to date"
		} else if !found.At.IsZero() {
			update = "None: its maker publishes no updates on the service"
		}
		if r, ok := found.Updates[part.Class]; ok {
			title, version = r.Name, firmware.FormatVersion(part.Version, r.Format)
			update = r.Text
			if r.Summary != "" {
				update += ": " + r.Summary
			}
			actions = []Action{{ID: "update", Title: "Update to " + r.Text, Long: true,
				Confirm: "Install version " + r.Text + " of " + r.Name + " at the next restart? Keep the machine on power until it is done."}}
		}
		s.Records = append(s.Records, Record{Key: part.Class, Title: title, Actions: actions,
			Values: Values{"kind": part.Kind.String(), "version": version, "update": update, "last": last}})
	}
	return []Section{s}, nil
}

func (p firmwarePage) Apply(ctx context.Context, c Change) (*Request, error) {
	switch c.Section + "/" + c.Action {
	case "devices/refresh":
		return nil, p.h.Stream(ctx, c.Output, firmwareTool, "check")
	case "devices/update":
		found, err := firmware.LoadFound(p.h.path("/"))
		if err != nil {
			return nil, err
		}
		if _, ok := found.Updates[c.Key]; !ok {
			return nil, wrongRequest(c)
		}
		return nil, p.h.Stream(ctx, c.Output, firmwareTool, "update", c.Key)
	}
	return nil, wrongRequest(c)
}
