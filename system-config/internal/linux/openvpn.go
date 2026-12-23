package linux

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	. "github.com/codemodify/alinux/system-config/settings"
)

// An OpenVPN connection made here is /etc/openvpn/client/NAME.conf, started by
// openvpn-client@NAME, with its user name and password beside it in NAME.auth, both
// for root's eyes only. OpenVPN sets the names it is given through systemd-resolved
// itself (its dns-updown).

const (
	openFolder = "etc/openvpn/client"
	openPrefix = "ovpn-"
)

func openFile(link, kind string) string { return filepath.Join(openFolder, link+kind) }

func openUnit(link string) string { return "openvpn-client@" + link + ".service" }

// openTunnels are the OpenVPN connections made here, as systemd has them now.
func (p vpn) openTunnels(ctx context.Context) []tunnel {
	var out []tunnel
	for _, path := range p.h.entries(openFolder) {
		name := filepath.Base(path)
		link, conf := strings.CutSuffix(name, ".conf")
		if !conf || !strings.HasPrefix(link, openPrefix) {
			continue
		}
		text := p.h.read(path)
		first, _, _ := strings.Cut(text, "\n")
		title, ours := strings.CutPrefix(first, vpnMark)
		if !ours {
			continue
		}
		t := tunnel{link: link, title: title, kind: "OpenVPN"}
		for _, line := range strings.Split(text, "\n") {
			if words := strings.Fields(line); len(words) >= 2 && words[0] == "remote" && t.server == "" {
				t.server = strings.Join(words[1:min(len(words), 3)], ":")
			}
		}
		out = append(out, t)
	}
	if len(out) == 0 {
		return nil
	}
	args := []string{"show", "--property=ActiveState,UnitFileState"}
	for _, t := range out {
		args = append(args, openUnit(t.link))
	}
	shown, _ := p.h.Run(ctx, "", "systemctl", args...)
	for i, block := range strings.Split(strings.TrimSpace(shown), "\n\n") {
		if i < len(out) {
			out[i].up = strings.Contains(block, "ActiveState=active")
			out[i].start = strings.Contains(block, "UnitFileState=enabled")
		}
	}
	return out
}

// ownOpen tells whether an OpenVPN connection of that name was made here.
func (p vpn) ownOpen(link string) bool {
	return strings.HasPrefix(link, openPrefix) && strings.HasPrefix(p.h.read(openFile(link, ".conf")), vpnMark)
}

func (p vpn) applyOpenVPN(ctx context.Context, c Change) (*Request, error) {
	systemctl := func(args ...string) error {
		_, err := p.h.Run(ctx, "", "systemctl", args...)
		return err
	}
	if c.Action == "openvpn" {
		title := strings.TrimSpace(c.Values["name"])
		link := p.linkFor(openPrefix, title)
		user, password := strings.TrimSpace(c.Values["user"]), c.Values["password"]
		if (user == "") != (password == "") {
			return nil, Errorf("password", "give both the user name and the password, or neither")
		}
		auth := ""
		if user != "" {
			auth = "/" + openFile(link, ".auth")
		}
		text, err := openConfig(c.Values["config"], title, auth)
		if err != nil {
			return nil, err
		}
		if auth != "" {
			if err = p.h.write(openFile(link, ".auth"), user+"\n"+password+"\n", 0o600); err != nil {
				return nil, err
			}
		}
		if err = p.h.write(openFile(link, ".conf"), text, 0o600); err != nil {
			return nil, err
		}
		return &Request{Area: "vpn", Section: "connections", Key: link, Action: "remove"}, nil
	}
	if !p.ownOpen(c.Key) {
		return nil, wrongRequest(c)
	}
	unit := openUnit(c.Key)
	switch c.Action {
	case "connect":
		return &Request{Area: "vpn", Section: "connections", Key: c.Key, Action: "disconnect"}, systemctl("start", unit)
	case "disconnect":
		return &Request{Area: "vpn", Section: "connections", Key: c.Key, Action: "connect"}, systemctl("stop", unit)
	case "remove":
		_ = systemctl("disable", "--now", unit)
		for _, kind := range []string{".conf", ".auth"} {
			if err := os.Remove(p.h.path(openFile(c.Key, kind))); err != nil && !os.IsNotExist(err) {
				return nil, err
			}
		}
		return nil, nil // its keys are gone: final
	case "":
		verb := "disable"
		if c.Values["start"] == On {
			verb = "enable"
		}
		return nil, systemctl(verb, unit)
	}
	return nil, wrongRequest(c)
}

// openConfig is a provider's .ovpn file as it is kept here: with a mark and the
// title first, the user name and password read from auth if it is not "", and
// without the scripts it names, which are not on this machine. Files it names
// instead of holding are refused: they are not here either.
func openConfig(text, title, auth string) (string, error) {
	out := []string{vpnMark + title, "# From the file the VPN provider gave; system-config changed what it says it changed."}
	remote, inside := false, ""
	for i, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		words := strings.Fields(line)
		if inside != "" {
			if len(words) == 1 && words[0] == "</"+inside+">" {
				inside = ""
			}
			out = append(out, line)
			continue
		}
		if len(words) == 0 || strings.HasPrefix(words[0], "#") || strings.HasPrefix(words[0], ";") {
			out = append(out, line)
			continue
		}
		if tag, ok := strings.CutPrefix(words[0], "<"); ok && strings.HasSuffix(tag, ">") && len(words) == 1 {
			inside = strings.TrimSuffix(tag, ">")
			out = append(out, line)
			continue
		}
		switch words[0] {
		case "remote":
			remote = true
		case "ca", "cert", "key", "tls-auth", "tls-crypt", "tls-crypt-v2", "pkcs12", "secret", "crl-verify", "dh", "extra-certs":
			if len(words) > 1 && words[1] != "[inline]" {
				return "", Errorf("config", "the OpenVPN file's line %d names the file %s; ask your provider for one with it inside (<%s> … </%s>)", i+1, words[1], words[0], words[0])
			}
		case "auth-user-pass":
			if auth == "" {
				return "", Errorf("user", "this VPN asks for a user name and password")
			}
			line = "auth-user-pass " + auth
		case "up", "down", "route-up", "route-pre-down", "ipchange", "client-connect", "client-disconnect", "learn-address",
			"tls-verify", "auth-user-pass-verify", "script-security", "plugin", "management", "log", "log-append", "status", "writepid", "cd", "chroot":
			out = append(out, "# system-config left out: "+line)
			continue
		}
		out = append(out, line)
	}
	if inside != "" {
		return "", Errorf("config", "the OpenVPN file's <%s> has no end", inside)
	}
	if !remote {
		return "", Errorf("config", "the OpenVPN file names no server (remote)")
	}
	if auth != "" && !strings.Contains(strings.Join(out, "\n"), "\nauth-user-pass ") {
		out = append(out, "auth-user-pass "+auth)
	}
	return strings.Join(out, "\n") + "\n", nil
}
