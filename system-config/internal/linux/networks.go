package linux

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"slices"
	"time"

	dbus "goframework.io/system-dbus"
)

// Each Wi-Fi network is public or not, and paid by the amount or not. On a public one
// the firewall lets nothing in, ports opened and remote shells too; on one paid by
// the amount, /run/system-config/metered says so to programs that download by
// themselves. A network without a password is public until said otherwise; cables are
// never either.
const networksFile = "etc/system-config/networks.json"

// meteredFile is there while the machine is on a network paid by the amount.
const meteredFile = "run/system-config/metered"

type networkPref struct {
	Public  *bool `json:"public,omitempty"` // nil: as its security says
	Metered bool  `json:"metered,omitempty"`
}

type networkPrefs map[string]networkPref // by "wifi:" and the network's name

func (h *Host) networkPrefs() networkPrefs {
	n := networkPrefs{}
	json.Unmarshal([]byte(h.read(networksFile)), &n)
	return n
}

func (h *Host) saveNetworkPrefs(n networkPrefs) error {
	for name, p := range n {
		if p == (networkPref{}) {
			delete(n, name)
		}
	}
	text, err := json.MarshalIndent(n, "", "  ")
	if err != nil {
		return err
	}
	return h.write(networksFile, string(text)+"\n", 0o644)
}

// public says whether a Wi-Fi network of a kind ("open", "psk", "8021x") is public.
func (n networkPrefs) public(name, kind string) bool {
	if p := n["wifi:"+name].Public; p != nil {
		return *p
	}
	return kind == "open"
}

// onNetwork is a Wi-Fi device and the network it is on.
type onNetwork struct{ device, name, kind string }

// wifiNow are the networks the Wi-Fi devices are on now. iwd is asked only if it runs,
// and briefly: the firewall never waits for it, nor starts it.
func (h *Host) wifiNow(ctx context.Context) []onNetwork {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	conn, err := h.bus(ctx)
	if err != nil {
		return nil
	}
	var all objects
	reply := conn.Object(iwd, "/").WithFlags(dbus.FlagNoAutoStart).Call(ctx, "org.freedesktop.DBus.ObjectManager.GetManagedObjects")
	if reply.Err != nil || reply.Store(&all) != nil {
		return nil
	}
	var out []onNetwork
	for _, interfaces := range all {
		st, ok := interfaces[iwd+".Station"]
		if !ok || value[string](st, "State") != "connected" {
			continue
		}
		network := all[value[dbus.ObjectPath](st, "ConnectedNetwork")][iwd+".Network"]
		device := all[value[dbus.ObjectPath](network, "Device")][iwd+".Device"]
		out = append(out, onNetwork{device: value[string](device, "Name"), name: value[string](network, "Name"), kind: value[string](network, "Type")})
	}
	return out
}

// shield is what the networks now ask of the firewall: the devices on public ones, and
// whether one is paid by the amount.
func (h *Host) shield(ctx context.Context) (public []string, metered bool) {
	prefs := h.networkPrefs()
	for _, n := range h.wifiNow(ctx) {
		if prefs.public(n.name, n.kind) {
			public = append(public, n.device)
		}
		metered = metered || prefs["wifi:"+n.name].Metered
	}
	slices.Sort(public)
	return public, metered
}

// FollowNetworks keeps the firewall and the metered mark as the networks the machine is
// on ask, as it joins and leaves them.
func FollowNetworks(ctx context.Context, h *Host) {
	changed := make(chan struct{}, 1)
	poke := func(*dbus.Message) {
		select {
		case changed <- struct{}{}:
		default:
		}
	}
	for ctx.Err() == nil {
		conn, err := h.bus(ctx)
		if err == nil {
			_, err = conn.SubscribeFunc(ctx, poke, dbus.Match{Sender: iwd})
		}
		if err == nil {
			break
		}
		select { // the bus or iwd may come later
		case <-ctx.Done():
			return
		case <-time.After(30 * time.Second):
		}
	}
	var last []string
	lastMetered, first := false, true
	tick := time.NewTicker(time.Minute) // in case a change was missed
	defer tick.Stop()
	for {
		public, metered := h.shield(ctx)
		if first || !slices.Equal(public, last) {
			if err := LoadFirewall(ctx, h); err != nil {
				log.Printf("the firewall, for the networks now: %v", err)
			}
		}
		if first || metered != lastMetered {
			if metered {
				h.write(meteredFile, "The network now is paid by the amount: download only what is asked for.\n", 0o644)
			} else {
				os.Remove(h.path(meteredFile))
			}
		}
		last, lastMetered, first = public, metered, false
		select {
		case <-ctx.Done():
			return
		case <-changed:
			time.Sleep(300 * time.Millisecond) // a join comes as several changes
		case <-tick.C:
		}
	}
}
