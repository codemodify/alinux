package linux

import (
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	. "github.com/codemodify/alinux/system-config/settings"
)

// Company Wi-Fi (802.1X, WPA-Enterprise) is joined with a sign-in of its own: a user
// name and password checked by the company's server, or a certificate of the
// machine's. iwd reads how from a provisioning file, /var/lib/iwd/NAME.8021x, which
// this writes from what the person gives; certificates go beside it.

const iwdFolder = "var/lib/iwd"

// eapJoin is the action that joins a company network for the first time.
func eapJoin() Action {
	return Action{ID: "join", Title: "Connect", Help: "This network signs in each person; your IT department says how", Fields: []Field{
		{ID: "method", Title: "Sign-in", Kind: Choice, Required: true, Options: []Option{
			{Value: "peap", Title: "User name and password (PEAP)"},
			{Value: "ttls-pap", Title: "User name and password (TTLS with PAP)"},
			{Value: "ttls-mschapv2", Title: "User name and password (TTLS with MSCHAPv2)"},
			{Value: "tls", Title: "Certificate (TLS)"}}, Default: "peap"},
		{ID: "identity", Title: "User name", Kind: Text, Required: true},
		{ID: "password", Title: "Password", Help: "For a sign-in with a password", Kind: Secret},
		{ID: "ca", Title: "Network's certificate", Help: "The company's CA certificate (.pem or .crt), so that no other network can pose as it. Without it the network is not checked", Kind: File},
		{ID: "domain", Title: "Server name", Help: "The sign-in server's name on its certificate, such as radius.example.com", Kind: Text},
		{ID: "cert", Title: "Your certificate", Help: "For a sign-in with a certificate (.pem)", Kind: File},
		{ID: "key", Title: "Your private key", Help: "For a sign-in with a certificate (.pem)", Kind: File},
		{ID: "passphrase", Title: "Key's password", Help: "If the private key has one", Kind: Secret},
	}}
}

// iwdName is the base name iwd gives a network's files: its name, or "=" and the name
// in hexadecimal where it has other letters than these.
func iwdName(ssid string) string {
	plain := ssid != "" && !strings.ContainsFunc(ssid, func(r rune) bool {
		return !(r < unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r)) || r == '-' || r == '_' || r == ' ')
	})
	if plain {
		return ssid
	}
	return "=" + hex.EncodeToString([]byte(ssid))
}

// keyValue writes a value the way iwd's settings files read it back the same.
func keyValue(v string) string {
	v = strings.ReplaceAll(v, `\`, `\\`)
	if strings.HasPrefix(v, " ") {
		v = `\s` + v[1:]
	}
	return v
}

// provision writes the file iwd joins a company network with.
func (p network) provision(ssid string, v Values) error {
	name := iwdName(ssid)
	method, identity := v["method"], v["identity"]
	password := v["password"]
	pem := func(kind, text string) (string, error) {
		if text == "" {
			return "", nil
		}
		if !strings.Contains(text, "-----BEGIN ") {
			return "", Errorf(kind, "this is not a PEM file (-----BEGIN …)")
		}
		file := filepath.Join(iwdFolder, "certs", name+"-"+kind+".pem")
		return "/" + file, p.h.write(file, text, 0o600)
	}
	ca, err := pem("ca", v["ca"])
	if err != nil {
		return err
	}
	lines := []string{"[Security]"}
	add := func(key, value string) {
		if value != "" {
			lines = append(lines, key+"="+keyValue(value))
		}
	}
	switch method {
	case "peap", "ttls-pap", "ttls-mschapv2":
		if password == "" {
			return Errorf("password", "this sign-in needs a password")
		}
		eap, inner := "PEAP", "MSCHAPV2"
		switch method {
		case "ttls-pap":
			eap, inner = "TTLS", "Tunneled-PAP"
		case "ttls-mschapv2":
			eap, inner = "TTLS", "Tunneled-MSCHAPv2"
		}
		add("EAP-Method", eap)
		add("EAP-Identity", identity)
		add("EAP-"+eap+"-CACert", ca)
		add("EAP-"+eap+"-ServerDomainMask", v["domain"])
		add("EAP-"+eap+"-Phase2-Method", inner)
		add("EAP-"+eap+"-Phase2-Identity", identity)
		add("EAP-"+eap+"-Phase2-Password", password)
	case "tls":
		if v["cert"] == "" || v["key"] == "" {
			return Errorf("cert", "a sign-in with a certificate needs your certificate and your private key")
		}
		cert, err := pem("cert", v["cert"])
		if err != nil {
			return err
		}
		key, err := pem("key", v["key"])
		if err != nil {
			return err
		}
		add("EAP-Method", "TLS")
		add("EAP-Identity", identity)
		add("EAP-TLS-CACert", ca)
		add("EAP-TLS-ServerDomainMask", v["domain"])
		add("EAP-TLS-ClientCert", cert)
		add("EAP-TLS-ClientKey", key)
		add("EAP-TLS-ClientKeyPassphrase", v["passphrase"])
	default:
		return Errorf("method", "%q is not a sign-in this knows", method)
	}
	lines = append(lines, "", "[Settings]", "AutoConnect=true")
	return p.h.write(filepath.Join(iwdFolder, name+".8021x"), strings.Join(lines, "\n")+"\n", 0o600)
}

// unprovision removes what provision wrote for a network.
func (p network) unprovision(ssid string) {
	name := iwdName(ssid)
	for _, file := range []string{name + ".8021x", "certs/" + name + "-ca.pem", "certs/" + name + "-cert.pem", "certs/" + name + "-key.pem"} {
		_ = os.Remove(p.h.path(filepath.Join(iwdFolder, file)))
	}
}
