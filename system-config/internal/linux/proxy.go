package linux

import (
	"context"
	"net/url"
	"strings"

	. "github.com/codemodify/alinux/system-config/settings"
)

// proxy is the web proxy for everyone's programs: the variables browsers and command-line
// tools follow (http_proxy and its kin), set for every session by systemd's
// environment.d. Programs started after the next login use it.
type proxy struct{ h *Host }

const proxyFile = "etc/environment.d/60-system-config-proxy.conf"

func (proxy) About() Area {
	return Area{ID: "proxy", Title: "Proxy", Help: "A web proxy for every program"}
}

// proxyValues are the file's address and exceptions.
func (p proxy) values() Values {
	v := Values{"on": Off, "address": "", "except": ""}
	for _, line := range strings.Split(p.h.read(proxyFile), "\n") {
		k, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		switch {
		case !ok:
		case k == "http_proxy":
			v["on"], v["address"] = On, value
		case k == "no_proxy":
			v["except"] = strings.ReplaceAll(value, ",", " ")
		}
	}
	return v
}

func (p proxy) Read(context.Context) ([]Section, error) {
	return []Section{{ID: "proxy", Title: "Proxy", Help: "Programs started after the next login use it", Fields: []Field{
		{ID: "on", Title: "Use a proxy", Kind: Switch},
		{ID: "address", Title: "Address", Help: "Such as http://proxy.example.org:3128", Kind: Text, When: "on"},
		{ID: "except", Title: "Not for", Help: "Names and addresses reached without it, such as localhost .example.org. Separate several with spaces", Kind: Text, When: "on"},
	}, Records: single(p.values())}}, nil
}

func (p proxy) Apply(_ context.Context, c Change) (*Request, error) {
	if c.Section != "proxy" {
		return nil, wrongRequest(c)
	}
	if c.Values["on"] != On {
		return nil, p.h.writeOwned(proxyFile, generated, c.Replace)
	}
	address := strings.TrimSpace(c.Values["address"])
	u, err := url.Parse(address)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "socks5" && u.Scheme != "socks5h") ||
		strings.ContainsAny(address, " \t\"'\\$") {
		return nil, Errorf("address", "give an address such as http://proxy.example.org:3128")
	}
	except := strings.Fields(c.Values["except"])
	for _, e := range except {
		if strings.ContainsAny(e, ",\"'\\$=") {
			return nil, Errorf("except", "give names and addresses, separated by spaces")
		}
	}
	if len(except) == 0 {
		except = []string{"localhost", "127.0.0.1", "::1"}
	}
	var b strings.Builder
	b.WriteString(generated)
	for _, k := range []string{"http_proxy", "https_proxy", "ftp_proxy", "all_proxy"} {
		b.WriteString(k + "=" + address + "\n" + strings.ToUpper(k) + "=" + address + "\n")
	}
	list := strings.Join(except, ",")
	b.WriteString("no_proxy=" + list + "\nNO_PROXY=" + list + "\n")
	return nil, p.h.writeOwned(proxyFile, b.String(), c.Replace)
}
