package linux

import (
	"context"
	"strings"

	"github.com/codemodify/alinux/system-config/firmware"
	. "github.com/codemodify/alinux/system-config/settings"
)

// firmwarePage shows the parts of the machine whose firmware UEFI can update (its
// table, ESRT), what they run and how their last update went. Updates themselves come
// once system-firmware can check what it fetches (goframework R999, R1000).
type firmwarePage struct{ h *Host }

func (firmwarePage) About() Area {
	return Area{ID: "firmware", Title: "Firmware", Help: "The firmware of the machine and its parts"}
}

func (p firmwarePage) Read(context.Context) ([]Section, error) {
	parts, err := firmware.Parts(p.h.path("/"))
	if err != nil {
		return nil, err
	}
	s := Section{ID: "devices", Title: "Parts with firmware", List: true,
		Help: "What the machine's firmware says it can update. Updates from the makers come in a later version",
		None: "This machine's firmware tells of no part it can update",
		Fields: []Field{
			{ID: "kind", Title: "What", Kind: Text, ReadOnly: true},
			{ID: "version", Title: "Version", Kind: Text, ReadOnly: true},
			{ID: "last", Title: "Last update", Kind: Text, ReadOnly: true},
		}}
	for _, part := range parts {
		last := "None yet"
		if part.LastVersion != 0 {
			last = part.LastStatus.String() + ", version " + firmware.FormatVersion(part.LastVersion, firmware.Plain)
		}
		s.Records = append(s.Records, Record{Key: part.Class, Title: strings.ToUpper(part.Class),
			Values: Values{"kind": part.Kind.String(), "version": firmware.FormatVersion(part.Version, firmware.Plain), "last": last}})
	}
	return []Section{s}, nil
}

func (p firmwarePage) Apply(_ context.Context, c Change) (*Request, error) {
	return nil, wrongRequest(c)
}
