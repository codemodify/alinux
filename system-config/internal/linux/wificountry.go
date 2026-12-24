package linux

import (
	"context"
	"log"
	"os"
	"sort"
	"strings"
	"time"

	. "github.com/codemodify/alinux/system-config/settings"
)

// The Wi-Fi country decides which channels the radio may use. Without one the kernel
// keeps to the rules every country allows: on a mini PC that hid half the networks
// around, those on 5 GHz with radar rules and all of 6 GHz. Automatic, the default,
// follows the time zone; a time zone of no country (UTC) leaves the world's rules.

const (
	wifiCountryFile = "etc/system-config/wifi-country" // "automatic" or two letters
	zoneTable       = "usr/share/zoneinfo/zone.tab"
	countryTable    = "usr/share/zoneinfo/iso3166.tab"
	automatic       = "automatic"
)

// wifiCountry is the choice and the country it comes to, "" for none.
func (h *Host) wifiCountry() (choice, country string) {
	choice = strings.TrimSpace(h.read(wifiCountryFile))
	if choice == "" {
		choice = automatic
	}
	if choice != automatic {
		return choice, choice
	}
	return choice, h.zoneCountry()
}

// zoneCountry is the country of the machine's time zone, "" for one of none.
func (h *Host) zoneCountry() string {
	target, err := os.Readlink(h.path("etc/localtime"))
	if err != nil {
		return ""
	}
	_, zone, ok := strings.Cut(target, "zoneinfo/")
	if !ok {
		return ""
	}
	for _, line := range strings.Split(h.read(zoneTable), "\n") {
		f := strings.Split(line, "\t")
		if len(f) >= 3 && !strings.HasPrefix(line, "#") && f[2] == zone {
			return f[0]
		}
	}
	return ""
}

// countryOptions are automatic and every country, by name.
func (h *Host) countryOptions() []Option {
	var out []Option
	for _, line := range strings.Split(h.read(countryTable), "\n") {
		code, name, ok := strings.Cut(line, "\t")
		if ok && len(code) == 2 && !strings.HasPrefix(line, "#") {
			out = append(out, Option{Value: code, Title: name})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Title < out[j].Title })
	return append([]Option{{Value: automatic, Title: "Automatic, by the time zone"}}, out...)
}

// countryField is the radio section's field for it.
func (h *Host) countryField() Field {
	return Field{ID: "country", Title: "Country", Kind: Choice, Options: h.countryOptions(),
		Help: "Where this machine is: the radio uses the channels allowed there. Without a country it keeps to the few every country allows"}
}

// setWifiCountry keeps the choice and uses it at once.
func (h *Host) setWifiCountry(choice string) error {
	if choice != automatic {
		if _, ok := FindOption(h.countryOptions(), choice); !ok || len(choice) != 2 {
			return Errorf("country", "%q is no country", choice)
		}
	}
	if err := h.write(wifiCountryFile, choice+"\n", 0o644); err != nil {
		return err
	}
	return h.useWifiCountry()
}

// useWifiCountry gives the kernel the country chosen, if there is one.
func (h *Host) useWifiCountry() error {
	if _, country := h.wifiCountry(); country != "" {
		return setRegulatory(country)
	}
	return nil
}

// FollowWifiCountry gives the kernel the Wi-Fi country when the service starts, which
// the kernel forgets at each start. The Wi-Fi driver may load a little later.
func FollowWifiCountry(ctx context.Context, h *Host) {
	if !h.exists("sys/class/ieee80211") && !h.exists("sys/module/cfg80211") {
		return
	}
	for try := 0; ; try++ {
		err := h.useWifiCountry()
		if err == nil {
			return
		}
		if try == 5 {
			log.Printf("%v", err)
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Duration(try+1) * 2 * time.Second):
		}
	}
}
