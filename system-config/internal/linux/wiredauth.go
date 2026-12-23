package linux

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	. "github.com/codemodify/alinux/system-config/settings"
)

// A company's cable network signs each machine in (802.1X) before it opens the port.
// system-wired-auth does it, from a file of each card's here, root's alone; this
// writes the file and starts it (system-wired-auth@CARD).

const (
	wiredFolder = "etc/system-config/wired"
	wiredStatus = "run/system-wired-auth"
)

func wiredService(card string) string { return "system-wired-auth@" + card + ".service" }

// wiredSignin is the action that turns the sign-in on, or changes it.
func wiredSignin() Action {
	a := eapJoin()
	a.ID, a.Title = "signin", "Company sign-in (802.1X)"
	a.Help = "For a network that signs each machine in before it lets it through; your IT department says how"
	fields := []Field{a.Fields[0], a.Fields[1],
		{ID: "anonymous", Title: "Outer name", Help: "Shown before the protected part, such as anonymous@example.com; your user name when empty", Kind: Text}}
	a.Fields = append(fields, a.Fields[2:]...)
	return a
}

// wiredRecord adds the sign-in to a cable card's line.
func (p network) wiredRecord(card string, r *Record) {
	if p.h.exists(filepath.Join("sys/class/net", card, "wireless")) {
		return // Wi-Fi signs in with iwd, per network
	}
	if !p.h.exists(filepath.Join(wiredFolder, card+".json")) {
		r.Values["signin"] = "None"
		r.Actions = append(r.Actions, wiredSignin())
		return
	}
	var s struct {
		Authorized bool
		Text       string
	}
	state := "On, not started yet"
	if json.Unmarshal([]byte(p.h.read(filepath.Join(wiredStatus, card+".json"))), &s) == nil && s.Text != "" {
		state = s.Text
	}
	r.Values["signin"] = state
	change := wiredSignin()
	change.Title = "Change the company sign-in"
	r.Actions = append(r.Actions, change, Action{ID: "signout", Title: "Stop the company sign-in", Confirm: "Stop signing in on " + card + "? A network that asks for it will not let this machine through."})
}

func (p network) applyWired(ctx context.Context, c Change) error {
	card := c.Key
	file := filepath.Join(wiredFolder, card+".json")
	if c.Action == "signout" {
		p.h.Run(ctx, "", "systemctl", "disable", "--now", wiredService(card))
		for _, name := range []string{file, filepath.Join(wiredFolder, card+"-ca.pem"), filepath.Join(wiredFolder, card+"-cert.pem"), filepath.Join(wiredFolder, card+"-key.pem")} {
			os.Remove(p.h.path(name))
		}
		return nil
	}
	v := c.Values
	method := v["method"]
	f := map[string]string{"method": method, "identity": strings.TrimSpace(v["identity"]), "anonymous": strings.TrimSpace(v["anonymous"]), "domain": strings.TrimSpace(v["domain"])}
	switch method {
	case "peap", "ttls-pap", "ttls-mschapv2":
		if v["password"] == "" {
			return Errorf("password", "a password is needed for this sign-in")
		}
		f["password"] = v["password"]
	case "tls":
		if v["cert"] == "" || v["key"] == "" {
			return Errorf("cert", "a certificate and its key are needed for this sign-in")
		}
		f["passphrase"] = v["passphrase"]
	default:
		return Errorf("method", "no such sign-in")
	}
	if f["identity"] == "" {
		return Errorf("identity", "a user name is needed")
	}
	pem := func(kind, text string) (string, error) {
		if text == "" {
			return "", nil
		}
		if !strings.Contains(text, "-----BEGIN ") {
			return "", Errorf(kind, "this is not a PEM file (-----BEGIN …)")
		}
		name := filepath.Join(wiredFolder, card+"-"+kind+".pem")
		return "/" + name, p.h.write(name, text, 0o600)
	}
	var err error
	if f["ca"], err = pem("ca", v["ca"]); err != nil {
		return err
	}
	if method == "tls" {
		if f["cert"], err = pem("cert", v["cert"]); err != nil {
			return err
		}
		if f["key"], err = pem("key", v["key"]); err != nil {
			return err
		}
	}
	for k, val := range f {
		if val == "" {
			delete(f, k)
		}
	}
	data, _ := json.MarshalIndent(f, "", "  ")
	if err := p.h.write(file, string(data)+"\n", 0o600); err != nil {
		return err
	}
	if _, err := p.h.Run(ctx, "", "systemctl", "enable", wiredService(card)); err != nil {
		return err
	}
	_, err = p.h.Run(ctx, "", "systemctl", "restart", wiredService(card))
	return err
}
