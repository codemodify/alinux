package linux

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"time"

	. "github.com/codemodify/alinux/system-config/settings"
	dbus "goframework.io/system-dbus"
)

type bluetooth struct{ h *Host }

func (bluetooth) About() Area {
	return Area{ID: "bluetooth", Title: "Bluetooth", Help: "Headphones, keyboards and other devices"}
}

const bluez = "org.bluez"

func adapter(all objects) dbus.ObjectPath {
	var first dbus.ObjectPath
	for path, interfaces := range all {
		if _, ok := interfaces[bluez+".Adapter1"]; ok && (first == "" || path < first) {
			first = path
		}
	}
	return first
}

func (p bluetooth) Read(ctx context.Context) ([]Section, error) {
	// The service runs only on a machine with an adapter; asking for it without
	// one would wait for its start to time out.
	if !p.h.exists("sys/class/bluetooth") {
		return nil, nil
	}
	all, err := p.h.objects(ctx, bluez)
	if err != nil {
		return nil, err
	}
	controller := adapter(all)
	if controller == "" {
		return nil, nil
	}
	a := all[controller][bluez+".Adapter1"]
	on := value[bool](a, "Powered")
	radio := Section{ID: "radio", Title: "Bluetooth", Instant: true, Fields: []Field{
		{ID: "on", Title: "Bluetooth", Kind: Switch},
		{ID: "name", Title: "This machine's name", Help: "As other devices see it", Kind: Text, Required: true},
		{ID: "visible", Title: "Visible to other devices", Help: "So that a phone or another computer finds this one", Kind: Switch},
		{ID: "address", Title: "Address", Kind: Text, ReadOnly: true},
	}, Records: single(Values{"on": SwitchValue(on), "name": value[string](a, "Alias"),
		"visible": SwitchValue(value[bool](a, "Discoverable")), "address": value[string](a, "Address")})}
	if !on {
		radio.Records[0].Lacks = []string{"visible"}
		return []Section{radio}, nil
	}
	list := Section{ID: "devices", Title: "Devices", List: true, Pick: true, Instant: true,
		None: "No devices paired. Put a device in pairing mode, then search.", Fields: []Field{
			{ID: "kind", Title: "Kind", Kind: Text, ReadOnly: true},
			{ID: "state", Title: "State", Kind: Text, ReadOnly: true},
			{ID: "battery", Title: "Battery", Kind: Text, ReadOnly: true},
			{ID: "name", Title: "Name", Kind: Text, Required: true},
			{ID: "connects", Title: "Connects", Kind: Choice, Required: true, Options: Titled(
				"itself", "By itself, when it is near",
				"asked", "Only when asked to",
				"never", "Never: blocked")},
			{ID: "address", Title: "Address", Kind: Text, ReadOnly: true},
		},
		Actions: []Action{{ID: "search", Title: "Search for devices", Help: "Put the device in pairing mode first. Takes 10 seconds"}}}
	for _, interfaces := range all {
		d, ok := interfaces[bluez+".Device1"]
		if !ok {
			continue
		}
		state := "Not paired"
		connects := "asked"
		switch {
		case value[bool](d, "Blocked"):
			state, connects = "Blocked", "never"
		case value[bool](d, "Connected"):
			state = "Connected"
		case value[bool](d, "Paired"):
			state = "Paired"
		}
		if connects != "never" && value[bool](d, "Trusted") {
			connects = "itself"
		}
		r := Record{Key: value[string](d, "Address"), Title: cmp.Or(value[string](d, "Alias"), value[string](d, "Address")), Values: Values{
			"kind": bluetoothKind(value[string](d, "Icon")), "state": state, "battery": "", "name": value[string](d, "Alias"),
			"connects": connects, "address": value[string](d, "Address")}}
		if b, ok := interfaces[bluez+".Battery1"]; ok {
			r.Values["battery"] = strconv.Itoa(int(value[byte](b, "Percentage"))) + "%"
			r.Title += " · " + r.Values["battery"]
		} else {
			r.Lacks = append(r.Lacks, "battery")
		}
		switch state {
		case "Blocked":
		case "Connected":
			r.Actions = []Action{{ID: "disconnect", Title: "Disconnect"}}
		case "Paired":
			r.Actions = []Action{{ID: "connect", Title: "Connect"}}
		default:
			r.Actions = []Action{{ID: "pair", Title: "Pair and connect", Long: true}}
			r.Lacks = append(r.Lacks, "connects", "name")
		}
		if value[bool](d, "Paired") {
			r.Actions = append(r.Actions, Action{ID: "forget", Title: "Forget", Confirm: "Forget " + r.Values["name"] + "? It must be paired again to be used."})
		}
		list.Records = append(list.Records, r)
	}
	order := map[string]string{"Connected": "0", "Paired": "1", "Blocked": "2", "Not paired": "3"}
	sort.Slice(list.Records, func(i, j int) bool {
		a, b := list.Records[i], list.Records[j]
		return order[a.Values["state"]]+a.Title+a.Key < order[b.Values["state"]]+b.Title+b.Key
	})
	return []Section{radio, list}, nil
}

// bluetoothKind says what a device is, from the icon BlueZ names for it.
func bluetoothKind(icon string) string {
	kinds := map[string]string{"audio-card": "Speakers", "audio-headphones": "Headphones", "audio-headset": "Headset",
		"input-keyboard": "Keyboard", "input-mouse": "Mouse", "input-tablet": "Drawing tablet", "input-gaming": "Game controller",
		"phone": "Phone", "computer": "Computer", "modem": "Modem", "network-wireless": "Network", "camera-photo": "Camera",
		"camera-video": "Camera", "printer": "Printer", "scanner": "Scanner", "multimedia-player": "Media player", "video-display": "Display"}
	return cmp.Or(kinds[icon], "Device")
}

func (p bluetooth) Apply(ctx context.Context, c Change) (*Request, error) {
	all, err := p.h.objects(ctx, bluez)
	if err != nil {
		return nil, err
	}
	controller := adapter(all)
	if c.Section == "radio" && c.Action == "" {
		set := func(field, property string, v any) error {
			if !c.Changed(field) {
				return nil
			}
			return p.h.setProperty(ctx, bluez, controller, bluez+".Adapter1."+property, v)
		}
		return nil, errors.Join(set("on", "Powered", c.Values["on"] == On), set("name", "Alias", c.Values["name"]),
			set("visible", "Discoverable", c.Values["visible"] == On))
	}
	if c.Action == "search" {
		if err = p.h.call(ctx, bluez, controller, bluez+".Adapter1.StartDiscovery", nil); err != nil {
			return nil, err
		}
		time.Sleep(searchTime)
		return nil, p.h.call(ctx, bluez, controller, bluez+".Adapter1.StopDiscovery", nil)
	}
	var device dbus.ObjectPath
	for path, interfaces := range all {
		if d, ok := interfaces[bluez+".Device1"]; ok && value[string](d, "Address") == c.Key {
			device = path
		}
	}
	if device == "" {
		return nil, Errorf("", "%s is not here now", c.Key)
	}
	reverse := func(action string) *Request {
		return &Request{Area: "bluetooth", Section: "devices", Key: c.Key, Action: action}
	}
	switch c.Action {
	case "":
		set := func(property string, v any) error {
			return p.h.setProperty(ctx, bluez, device, bluez+".Device1."+property, v)
		}
		var errs []error
		if c.Changed("name") {
			errs = append(errs, set("Alias", c.Values["name"]))
		}
		if c.Changed("connects") {
			errs = append(errs, set("Blocked", c.Values["connects"] == "never"), set("Trusted", c.Values["connects"] == "itself"))
		}
		return nil, errors.Join(errs...)
	case "connect":
		return reverse("disconnect"), p.h.call(ctx, bluez, device, bluez+".Device1.Connect", nil)
	case "disconnect":
		return reverse("connect"), p.h.call(ctx, bluez, device, bluez+".Device1.Disconnect", nil)
	case "forget":
		return nil, p.h.call(ctx, bluez, controller, bluez+".Adapter1.RemoveDevice", []any{device})
	case "pair":
		return reverse("forget"), p.pair(ctx, c, device)
	}
	return nil, wrongRequest(c)
}

var searchTime = 10 * time.Second

// pair pairs with a device the user chose. A keyboard shows that it is the right
// one by typing the code the agent prints.
func (p bluetooth) pair(ctx context.Context, c Change, device dbus.ObjectPath) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	conn, err := p.h.bus(ctx)
	if err != nil {
		return err
	}
	show := func(code string) { fmt.Fprintf(c.Output, "Type %s on the device, then Enter.\n", code) }
	refuse := &dbus.Error{Name: bluez + ".Error.Rejected"}
	ours := func(d dbus.ObjectPath) error {
		if d != device {
			return refuse
		}
		return nil
	}
	err = conn.Export(agentPath, dbus.Interface{Name: bluez + ".Agent1", Methods: map[string]any{
		"Release": func() {},
		"Cancel":  func() {},
		"RequestPinCode": func(d dbus.ObjectPath) (string, error) {
			show("0000")
			return "0000", ours(d)
		},
		"DisplayPinCode": func(d dbus.ObjectPath, code string) error { show(code); return ours(d) },
		"DisplayPasskey": func(d dbus.ObjectPath, code uint32, typed uint16) error {
			if typed == 0 {
				show(fmt.Sprintf("%06d", code))
			}
			return ours(d)
		},
		"RequestPasskey":       func(dbus.ObjectPath) (uint32, error) { return 0, refuse },
		"RequestConfirmation":  func(d dbus.ObjectPath, _ uint32) error { return ours(d) },
		"RequestAuthorization": func(d dbus.ObjectPath) error { return ours(d) },
		"AuthorizeService":     func(d dbus.ObjectPath, _ string) error { return ours(d) },
	}})
	if err != nil {
		return err
	}
	defer conn.Unexport(agentPath, bluez+".Agent1")
	manager := conn.Object(bluez, "/org/bluez")
	if err = manager.Call(ctx, bluez+".AgentManager1.RegisterAgent", agentPath, "DisplayOnly").Err; err != nil {
		return explain(err)
	}
	defer manager.Call(context.WithoutCancel(ctx), bluez+".AgentManager1.UnregisterAgent", agentPath)
	target := conn.Object(bluez, device)
	if err = target.Call(ctx, bluez+".Device1.Pair").Err; err != nil {
		return fmt.Errorf("could not pair: %w", explain(err))
	}
	// Trusted devices may reconnect by themselves.
	if err = target.SetProperty(ctx, bluez+".Device1.Trusted", true); err != nil {
		return explain(err)
	}
	if err = target.Call(ctx, bluez+".Device1.Connect").Err; err != nil {
		return fmt.Errorf("paired, but could not connect: %w", explain(err))
	}
	return nil
}
