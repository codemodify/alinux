package linux

import (
	"context"
	"encoding/base64"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	. "github.com/codemodify/alinux/system-config/settings"
)

// vpn is the connections to private networks through the internet. WireGuard needs
// nothing more than systemd-networkd: a tunnel is a .netdev and a .network file
// of its own, made from the file a VPN provider gives (wg-quick's format). OpenVPN,
// where it is installed, runs each as openvpn-client@NAME (openvpn.go).
type vpn struct{ h *Host }

func (vpn) About() Area {
	return Area{ID: "vpn", Title: "VPN", Help: "Connections to private networks through the internet"}
}

// vpnFolder holds the connections' files.
const vpnFolder = "etc/systemd/network"

// vpnMark starts the .netdev of a tunnel made here, with its title after it.
const vpnMark = "# system-config VPN: "

func vpnFile(link, kind string) string { return filepath.Join(vpnFolder, "60-"+link+kind) }

func (p vpn) Read(ctx context.Context) ([]Section, error) {
	list := Section{ID: "connections", Title: "Connections", List: true,
		None: "No VPN yet. Add one from the file your VPN provider gave you.",
		Fields: []Field{
			{ID: "kind", Title: "Kind", Kind: Text, ReadOnly: true},
			{ID: "state", Title: "State", Kind: Text, ReadOnly: true},
			{ID: "server", Title: "Server", Kind: Text, ReadOnly: true},
			{ID: "start", Title: "Connect at start", Help: "Connect whenever the machine starts", Kind: Switch},
		},
		Actions: []Action{{ID: "wireguard", Title: "Add WireGuard", Help: "From the .conf file your VPN provider gave you", Fields: []Field{
			{ID: "name", Title: "Name", Help: "What to call it, such as Office", Kind: Text, Required: true},
			{ID: "config", Title: "WireGuard file", Help: "The .conf file, with [Interface] and [Peer]", Kind: File, Required: true},
		}}}}
	if p.h.exists("usr/bin/openvpn") {
		list.Actions = append(list.Actions, Action{ID: "openvpn", Title: "Add OpenVPN", Help: "From the .ovpn file your VPN provider gave you", Fields: []Field{
			{ID: "name", Title: "Name", Help: "What to call it, such as Office", Kind: Text, Required: true},
			{ID: "config", Title: "OpenVPN file", Help: "The .ovpn file, with its certificates inside", Kind: File, Required: true},
			{ID: "user", Title: "User name", Help: "If the VPN asks for one", Kind: Text},
			{ID: "password", Title: "Password", Help: "If the VPN asks for one", Kind: Secret},
		}})
	}
	tunnels := p.connections()
	for i := range tunnels {
		tunnels[i].kind, tunnels[i].up = "WireGuard", p.up(tunnels[i].link)
	}
	tunnels = append(tunnels, p.openTunnels(ctx)...)
	sort.SliceStable(tunnels, func(i, j int) bool { return tunnels[i].title < tunnels[j].title })
	for _, c := range tunnels {
		r := Record{Key: c.link, Title: c.title, Values: Values{"kind": c.kind, "server": c.server, "start": SwitchValue(c.start)}}
		r.Values["state"] = "not connected"
		action := Action{ID: "connect", Title: "Connect"}
		if c.up {
			r.Values["state"] = "connected"
			action = Action{ID: "disconnect", Title: "Disconnect"}
		}
		r.Actions = []Action{action, {ID: "remove", Title: "Remove", Confirm: "Remove " + c.title + " and its keys?"}}
		list.Records = append(list.Records, r)
	}
	return []Section{list}, nil
}

// tunnel is a VPN connection made here.
type tunnel struct {
	link, title, server, kind string
	start, up                 bool
}

func (p vpn) connections() []tunnel {
	var out []tunnel
	for _, path := range p.h.entries(vpnFolder) {
		name := filepath.Base(path)
		if !strings.HasPrefix(name, "60-") || !strings.HasSuffix(name, ".netdev") {
			continue
		}
		text := p.h.read(path)
		first, _, _ := strings.Cut(text, "\n")
		title, ours := strings.CutPrefix(first, vpnMark)
		if !ours {
			continue
		}
		link := strings.TrimSuffix(strings.TrimPrefix(name, "60-"), ".netdev")
		c := tunnel{link: link, title: title}
		for _, line := range strings.Split(text, "\n") {
			if v, ok := strings.CutPrefix(line, "Endpoint="); ok {
				c.server = v
			}
		}
		c.start = strings.Contains(p.h.read(vpnFile(link, ".network")), "ActivationPolicy=up")
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].title < out[j].title })
	return out
}

// up tells whether the tunnel's link is up.
func (p vpn) up(link string) bool {
	flags, err := strconv.ParseUint(strings.TrimPrefix(p.h.line("sys/class/net/"+link+"/flags"), "0x"), 16, 64)
	return err == nil && flags&1 != 0
}

func (p vpn) Apply(ctx context.Context, c Change) (*Request, error) {
	if c.Section != "connections" {
		return nil, wrongRequest(c)
	}
	if c.Action == "openvpn" || strings.HasPrefix(c.Key, openPrefix) {
		return p.applyOpenVPN(ctx, c)
	}
	networkctl := func(args ...string) error {
		_, err := p.h.Run(ctx, "", "networkctl", args...)
		return err
	}
	switch c.Action {
	case "wireguard":
		w, err := parseWireGuard(c.Values["config"])
		if err != nil {
			return nil, err
		}
		title := strings.TrimSpace(c.Values["name"])
		link := p.linkFor("wg-", title)
		if err = p.writeWireGuard(ctx, link, title, w); err != nil {
			return nil, err
		}
		if err = networkctl("reload"); err != nil {
			return nil, err
		}
		return &Request{Area: "vpn", Section: "connections", Key: link, Action: "remove"}, nil
	case "connect", "disconnect":
		if !p.ours(c.Key) {
			return nil, wrongRequest(c)
		}
		verb, back := "up", "disconnect"
		if c.Action == "disconnect" {
			verb, back = "down", "connect"
		}
		if err := networkctl(verb, c.Key); err != nil {
			return nil, err
		}
		return &Request{Area: "vpn", Section: "connections", Key: c.Key, Action: back}, nil
	case "remove":
		if !p.ours(c.Key) {
			return nil, wrongRequest(c)
		}
		if p.up(c.Key) {
			_ = networkctl("down", c.Key)
		}
		for _, kind := range []string{".netdev", ".network", ".key", ".psk"} {
			if err := os.Remove(p.h.path(vpnFile(c.Key, kind))); err != nil && !os.IsNotExist(err) {
				return nil, err
			}
		}
		if err := networkctl("reload"); err != nil {
			return nil, err
		}
		if p.h.exists("sys/class/net/" + c.Key) {
			_ = networkctl("delete", c.Key)
		}
		return nil, nil // its keys are gone: final
	case "":
		if !p.ours(c.Key) {
			return nil, wrongRequest(c)
		}
		policy := "manual"
		if c.Values["start"] == On {
			policy = "up"
		}
		file := vpnFile(c.Key, ".network")
		text := p.h.read(file)
		for _, old := range []string{"ActivationPolicy=manual", "ActivationPolicy=up"} {
			text = strings.Replace(text, old, "ActivationPolicy="+policy, 1)
		}
		if err := p.h.write(file, text, 0o644); err != nil {
			return nil, err
		}
		return nil, networkctl("reload")
	}
	return nil, wrongRequest(c)
}

// ours tells whether a tunnel of that name was made here.
func (p vpn) ours(link string) bool {
	return strings.HasPrefix(p.h.read(vpnFile(link, ".netdev")), vpnMark)
}

// linkFor is a free name for a tunnel's title, starting with prefix: wg-office.
func (p vpn) linkFor(prefix, title string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(title) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	base := prefix + b.String()
	if base == prefix {
		base += "vpn"
	}
	base = base[:min(len(base), 13)] // links have at most 15 letters; two for a number
	link := base
	taken := func(link string) bool {
		return p.h.exists(vpnFile(link, ".netdev")) || p.h.exists("sys/class/net/"+link) || p.h.exists(openFile(link, ".conf"))
	}
	for i := 2; taken(link); i++ {
		link = base + strconv.Itoa(i)
	}
	return link
}

// wireGuard is what a wg-quick file says.
type wireGuard struct {
	privateKey, addresses, dns, mtu string
	peers                           []peer
}

type peer struct {
	publicKey, presharedKey, allowed, endpoint, keepalive string
}

// all tells whether the peer takes all traffic, not only that of its own network.
func (w wireGuard) all() bool {
	for _, p := range w.peers {
		for _, a := range strings.Split(p.allowed, ",") {
			if prefix, err := netip.ParsePrefix(strings.TrimSpace(a)); err == nil && prefix.Bits() == 0 {
				return true
			}
		}
	}
	return false
}

// parseWireGuard reads a wg-quick file. Its scripts (PostUp and the like) are not run:
// what they do is the business of the machine's own settings.
func parseWireGuard(text string) (wireGuard, error) {
	var w wireGuard
	part := ""
	fail := func(line int, why string) (wireGuard, error) {
		return wireGuard{}, Errorf("config", "the WireGuard file's line %d: %s", line, why)
	}
	for i, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || line[0] == '#' || line[0] == ';' {
			continue
		}
		if strings.HasPrefix(line, "[") {
			part = strings.ToLower(strings.Trim(line, "[] "))
			if part == "peer" {
				w.peers = append(w.peers, peer{})
			} else if part != "interface" {
				return fail(i+1, "unknown part "+line)
			}
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			return fail(i+1, "no = in it")
		}
		key, value = strings.ToLower(strings.TrimSpace(key)), strings.TrimSpace(value)
		if strings.ContainsAny(value, "\r\n") {
			return fail(i+1, "a value goes on one line")
		}
		switch {
		case part == "interface" && key == "privatekey":
			if !wireGuardKey(value) {
				return fail(i+1, "the private key is not a WireGuard key")
			}
			w.privateKey = value
		case part == "interface" && key == "address":
			w.addresses = list(w.addresses, value)
		case part == "interface" && key == "dns":
			w.dns = list(w.dns, value)
		case part == "interface" && key == "mtu":
			if n, err := strconv.Atoi(value); err != nil || n < 576 || n > 9000 {
				return fail(i+1, "MTU is not a size")
			}
			w.mtu = value
		case part == "peer" && key == "publickey":
			if !wireGuardKey(value) {
				return fail(i+1, "the public key is not a WireGuard key")
			}
			w.peers[len(w.peers)-1].publicKey = value
		case part == "peer" && key == "presharedkey":
			if !wireGuardKey(value) {
				return fail(i+1, "the preshared key is not a WireGuard key")
			}
			w.peers[len(w.peers)-1].presharedKey = value
		case part == "peer" && key == "allowedips":
			w.peers[len(w.peers)-1].allowed = list(w.peers[len(w.peers)-1].allowed, value)
		case part == "peer" && key == "endpoint":
			if _, _, err := net.SplitHostPort(value); err != nil {
				return fail(i+1, "the endpoint is not a server and port")
			}
			w.peers[len(w.peers)-1].endpoint = value
		case part == "peer" && key == "persistentkeepalive":
			if n, err := strconv.Atoi(value); err != nil || n < 0 || n > 65535 {
				return fail(i+1, "PersistentKeepalive is not seconds")
			}
			w.peers[len(w.peers)-1].keepalive = value
		case part == "":
			return fail(i+1, "a setting before [Interface]")
		}
	}
	switch {
	case w.privateKey == "":
		return wireGuard{}, Errorf("config", "the WireGuard file has no PrivateKey")
	case w.addresses == "":
		return wireGuard{}, Errorf("config", "the WireGuard file has no Address")
	case len(w.peers) == 0:
		return wireGuard{}, Errorf("config", "the WireGuard file has no [Peer]")
	}
	for _, a := range strings.Split(w.addresses, ",") {
		if _, err := netip.ParsePrefix(strings.TrimSpace(a)); err != nil {
			if _, err = netip.ParseAddr(strings.TrimSpace(a)); err != nil {
				return wireGuard{}, Errorf("config", "the WireGuard file's Address %q is not an address", strings.TrimSpace(a))
			}
		}
	}
	for _, p := range w.peers {
		if p.publicKey == "" || p.allowed == "" {
			return wireGuard{}, Errorf("config", "each [Peer] needs a PublicKey and AllowedIPs")
		}
		for _, a := range strings.Split(p.allowed, ",") {
			if _, err := netip.ParsePrefix(strings.TrimSpace(a)); err != nil {
				return wireGuard{}, Errorf("config", "AllowedIPs %q is not a network", strings.TrimSpace(a))
			}
		}
	}
	return w, nil
}

func list(have, more string) string {
	if have == "" {
		return more
	}
	return have + ", " + more
}

func wireGuardKey(s string) bool {
	b, err := base64.StdEncoding.DecodeString(s)
	return err == nil && len(b) == 32
}

// vpnTable is the routing table, and the mark of the tunnel's own packets, of a
// tunnel that takes all traffic, as wg-quick does it: what is not marked goes
// through the tunnel; the tunnel's packets themselves take the main table.
const vpnTable = 51820

func (p vpn) writeWireGuard(ctx context.Context, link, title string, w wireGuard) error {
	table := vpnTable
	for _, c := range p.connections() {
		if strings.Contains(p.h.read(vpnFile(c.link, ".netdev")), "FirewallMark=") {
			table++ // each its own
		}
	}
	netdev := fmt.Sprintf("%s%s\n[NetDev]\nName=%s\nKind=wireguard\nDescription=%s\n", vpnMark, title, link, title)
	if w.mtu != "" {
		netdev += "MTUBytes=" + w.mtu + "\n"
	}
	netdev += fmt.Sprintf("\n[WireGuard]\nPrivateKeyFile=/%s\n", vpnFile(link, ".key"))
	if w.all() {
		netdev += fmt.Sprintf("FirewallMark=%d\nRouteTable=%d\n", table, table)
	} else {
		netdev += "RouteTable=main\n"
	}
	var psk []string
	for _, peer := range w.peers {
		netdev += "\n[WireGuardPeer]\nPublicKey=" + peer.publicKey + "\nAllowedIPs=" + peer.allowed + "\n"
		if peer.endpoint != "" {
			netdev += "Endpoint=" + peer.endpoint + "\n"
		}
		if peer.keepalive != "" {
			netdev += "PersistentKeepalive=" + peer.keepalive + "\n"
		}
		if peer.presharedKey != "" {
			psk = append(psk, peer.presharedKey)
			netdev += "PresharedKeyFile=/" + vpnFile(link, ".psk") + "\n"
		}
	}
	for _, k := range psk {
		if k != psk[0] {
			return Errorf("config", "the peers have different preshared keys; this takes one for all")
		}
	}
	network := "[Match]\nName=" + link + "\n\n[Link]\nActivationPolicy=manual\nRequiredForOnline=no\n\n[Network]\n"
	for _, a := range strings.Split(w.addresses, ",") {
		network += "Address=" + strings.TrimSpace(a) + "\n"
	}
	var domains []string
	for _, d := range strings.Split(w.dns, ",") {
		if d = strings.TrimSpace(d); d == "" {
			continue
		}
		if _, err := netip.ParseAddr(d); err == nil {
			network += "DNS=" + d + "\n"
		} else {
			domains = append(domains, d)
		}
	}
	if w.all() {
		domains = append(domains, "~.") // every name is looked up through the tunnel
		network += "DNSDefaultRoute=yes\n"
	}
	if len(domains) > 0 {
		network += "Domains=" + strings.Join(domains, " ") + "\n"
	}
	if w.all() {
		network += fmt.Sprintf("\n[RoutingPolicyRule]\nFamily=both\nTable=main\nSuppressPrefixLength=0\nPriority=%d\n", table-1)
		network += fmt.Sprintf("\n[RoutingPolicyRule]\nFamily=both\nFirewallMark=%d\nInvertRule=yes\nTable=%d\nPriority=%d\n", table, table, table)
	}
	// The keys are for systemd-networkd's eyes only.
	secret := func(name, key string) error {
		if err := p.h.write(name, key+"\n", 0o640); err != nil {
			return err
		}
		_, err := p.h.Run(ctx, "", "chgrp", "systemd-network", p.h.path(name))
		return err
	}
	if err := secret(vpnFile(link, ".key"), w.privateKey); err != nil {
		return err
	}
	if len(psk) > 0 {
		if err := secret(vpnFile(link, ".psk"), psk[0]); err != nil {
			return err
		}
	}
	if err := p.h.write(vpnFile(link, ".network"), network, 0o644); err != nil {
		return err
	}
	return p.h.write(vpnFile(link, ".netdev"), netdev, 0o644)
}
