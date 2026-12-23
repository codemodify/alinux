package linux

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	. "github.com/codemodify/alinux/system-config/settings"
)

// firewall decides what other machines may reach on this one.
type firewall struct{ h *Host }

func (firewall) About() Area {
	return Area{ID: "firewall", Title: "Firewall", Help: "What other machines can reach here"}
}

const firewallFile = "etc/system-config/firewall.json"

type firewallRules struct {
	Enabled bool `json:"enabled"`
	// SSH is OpenSSH's port, as kept before the remote shells had a page of their own.
	SSH     bool          `json:"remote_login,omitempty"`
	Allowed []allowedPort `json:"allowed"`
	// Remote are the remote shells turned on, whose ports are open (remote.go).
	Remote []string `json:"remote,omitempty"`
	// Discovery lets in what devices on this network say about themselves.
	Discovery bool `json:"discovery,omitempty"`

	hotspot string // the Wi-Fi device sharing as a hotspot now
}

type allowedPort struct {
	Name     string `json:"name"`
	Ports    string `json:"ports"`
	Protocol string `json:"protocol"`
}

// rules are the saved ones. A machine that never set any is protected.
func (p firewall) rules() (firewallRules, error) {
	r := firewallRules{Enabled: true}
	text := p.h.read(firewallFile)
	if text == "" {
		return r, nil
	}
	if err := json.Unmarshal([]byte(text), &r); err != nil {
		return r, fmt.Errorf("/%s: %w", firewallFile, err)
	}
	if r.SSH && !slices.Contains(r.Remote, "openssh") {
		r.Remote = append(r.Remote, "openssh")
	}
	r.SSH = false
	return r, nil
}

// validDevice is a network device's name, as the kernel allows them.
var validDeviceName = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,15}$`)

func validDevice(name string) bool { return validDeviceName.MatchString(name) }

var portRange = regexp.MustCompile(`^(\d{1,5})(?:-(\d{1,5}))?$`)

func validPorts(s string) bool {
	m := portRange.FindStringSubmatch(s)
	if m == nil {
		return false
	}
	first, _ := strconv.Atoi(m[1])
	last := first
	if m[2] != "" {
		last, _ = strconv.Atoi(m[2])
	}
	return first >= 1 && first <= last && last <= 65535
}

// ruleset is the rules for nft. It has a table of its own and leaves others be. Nothing
// comes in through the devices on public networks but answers and the network's own
// help (DHCPv6), whatever is opened.
func (r firewallRules) ruleset(public ...string) (string, error) {
	// Naming the table first makes deleting it work when it does not exist.
	b := strings.Builder{}
	b.WriteString("table inet system_config\ndelete table inet system_config\n")
	if !r.Enabled {
		return b.String(), nil
	}
	b.WriteString(`table inet system_config {
	chain incoming {
		type filter hook input priority filter; policy drop;
		iif lo accept
		ct state established,related accept
		ct state invalid drop
		meta l4proto { icmp, ipv6-icmp } accept
		ip6 saddr fe80::/10 udp dport 546 accept
`)
	if hotspot := r.hotspot; hotspot != "" { // its guests ask it for addresses
		if !validDevice(hotspot) {
			return "", fmt.Errorf("%q is not a network device", hotspot)
		}
		fmt.Fprintf(&b, "\t\tiifname %q udp dport 67 accept\n", hotspot)
	}
	for _, device := range public {
		if !validDevice(device) {
			return "", fmt.Errorf("%q is not a network device", device)
		}
		fmt.Fprintf(&b, "\t\tiifname %q drop\n", device)
	}
	open := map[string]bool{}
	for _, name := range r.Remote {
		if s, ok := remoteServer(name); ok && !open[s.port] {
			open[s.port] = true
			fmt.Fprintf(&b, "\t\t%s dport %s accept\n", s.protocol, s.port)
		}
	}
	if r.Discovery {
		b.WriteString("\t\tudp dport 5353 ip daddr 224.0.0.251 accept\n\t\tudp dport 5353 ip6 daddr ff02::fb accept\n")
	}
	for _, a := range r.Allowed {
		if !validPorts(a.Ports) {
			return "", fmt.Errorf("/%s: %q is not a port", firewallFile, a.Ports)
		}
		for _, protocol := range []string{"tcp", "udp"} {
			if a.Protocol == protocol || a.Protocol == "both" {
				fmt.Fprintf(&b, "\t\t%s dport %s accept\n", protocol, a.Ports)
			}
		}
	}
	b.WriteString("\t}\n}\n")
	return b.String(), nil
}

// LoadFirewall puts the saved rules into effect, as the machine starts.
func LoadFirewall(ctx context.Context, h *Host) error {
	r, err := firewall{h}.rules()
	if err != nil {
		// Unreadable rules must not leave the machine open.
		r = firewallRules{Enabled: true}
	}
	public, _ := h.shield(ctx)
	r.hotspot, _, _ = strings.Cut(h.read(hotspotNow), "\n")
	text, ruleErr := r.ruleset(public...)
	if ruleErr != nil {
		err = ruleErr
		text, _ = firewallRules{Enabled: true}.ruleset()
	}
	if _, loadErr := h.Run(ctx, text, "nft", "--file", "-"); loadErr != nil {
		return loadErr
	}
	return err
}

func (p firewall) Read(ctx context.Context) ([]Section, error) {
	r, err := p.rules()
	if err != nil {
		return nil, err
	}
	allowed := Section{ID: "allowed", Title: "Open ports", Help: "Programs here that other machines may reach", List: true, Export: true, Add: "add", KeyField: "name", Fields: portFields(),
		Actions: []Action{{ID: "add", Title: "Open a port", Fields: append([]Field{{ID: "name", Title: "Name", Help: "What it is for", Kind: Text, Required: true}}, portFields()...)}}}
	for _, a := range r.Allowed {
		allowed.Records = append(allowed.Records, Record{Key: a.Name, Title: a.Name, Values: Values{"ports": a.Ports, "protocol": a.Protocol},
			Actions: []Action{{ID: "remove", Title: "Close"}}})
	}
	return []Section{
		{ID: "protection", Title: "Protection", KeepWithin: 60, Export: true, Fields: []Field{
			{ID: "enabled", Title: "Firewall", Help: "Blocks connections from other machines, except to the ports opened below and to the remote shells turned on", Kind: Switch},
		}, Records: single(Values{"enabled": SwitchValue(r.Enabled)})}, allowed}, nil
}

func portFields() []Field {
	return []Field{
		{ID: "ports", Title: "Port", Help: "A number, or a range such as 8000-8010", Kind: Text, Required: true},
		{ID: "protocol", Title: "Protocol", Kind: Choice, Required: true, Options: Titled("tcp", "TCP", "udp", "UDP", "both", "TCP and UDP")}}
}

// put makes rules hold now and from the next start on.
func (p firewall) put(ctx context.Context, r firewallRules) error {
	public, _ := p.h.shield(ctx)
	r.hotspot, _, _ = strings.Cut(p.h.read(hotspotNow), "\n")
	rules, err := r.ruleset(public...)
	if err != nil {
		return err
	}
	text, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	if _, err = p.h.Run(ctx, rules, "nft", "--file", "-"); err != nil {
		return err
	}
	return p.h.write(firewallFile, string(text)+"\n", 0o644)
}

func (p firewall) Apply(ctx context.Context, c Change) (undo *Request, err error) {
	r, err := p.rules()
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(r.Allowed, func(a allowedPort) bool { return a.Name == c.Key })
	if ports, ok := c.Values["ports"]; ok && !validPorts(ports) {
		return nil, Errorf("ports", "write a port from 1 to 65535, or a range such as 8000-8010")
	}
	entry := allowedPort{c.Key, c.Values["ports"], c.Values["protocol"]}
	switch {
	case c.Section == "protection" && c.Action == "":
		r.Enabled = c.Values["enabled"] == On
	case c.Section != "allowed":
		return nil, wrongRequest(c)
	case c.Action == "":
		r.Allowed[i] = entry
	case c.Action == "add":
		entry.Name = c.Values["name"]
		if slices.ContainsFunc(r.Allowed, func(a allowedPort) bool { return a.Name == entry.Name }) {
			return nil, Errorf("name", "%s is already there", entry.Name)
		}
		r.Allowed = append(r.Allowed, entry)
		undo = &Request{Area: "firewall", Section: "allowed", Key: entry.Name, Action: "remove"}
	case c.Action == "remove":
		undo = &Request{Area: "firewall", Section: "allowed", Action: "add",
			Values: Values{"name": c.Key, "ports": c.Before["ports"], "protocol": c.Before["protocol"]}}
		r.Allowed = slices.Delete(r.Allowed, i, i+1)
	}
	if err = p.put(ctx, r); err != nil {
		return nil, err
	}
	return undo, err
}
