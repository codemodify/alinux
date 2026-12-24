package linux

import (
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	. "github.com/codemodify/alinux/system-config/settings"
)

// sound belongs to the user who is logged in, so it runs as that user. Like
// KDE's page it tells of every speaker and microphone, each by itself: whether
// it is the one used, its volume and balance, the socket it plays through and
// the card's profile; and of every app playing or recording, with its own
// volume and the device it uses.
type sound struct{ h *Host }

func (sound) About() Area {
	return Area{ID: "sound", Title: "Sound", Help: "Speakers, microphones, and the apps playing sound"}
}

// soundDevice is a speaker or a microphone as PipeWire describes it, or an app's
// stream when Stream is set.
type soundDevice struct {
	ID          int
	Name        string
	Description string
	Output      bool
	Stream      bool
	App         string // the app playing or recording
	Mute        bool
	Volume      string // percent, as people and wpctl count it
	Balance     string // -100 (left only) to 100 (right only); "" unless two channels
	Card        int    // PipeWire's device the node is part of; 0 when none
	CardIndex   int    // the node's place among the card's devices, for its routes
	Bus         string
	Target      string // where a stream was sent; "" for the default
	channels    []float64
}

type pwProfile struct {
	Index       int    `json:"index"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Available   string `json:"available"`
}

type pwRoute struct {
	Index       int    `json:"index"`
	Direction   string `json:"direction"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Available   string `json:"available"`
	Device      int    `json:"device"`
	Devices     []int  `json:"devices"`
}

// pwObject is the part of pw-dump's description of an object that is read here.
type pwObject struct {
	ID   int    `json:"id"`
	Type string `json:"type"`
	Info *struct {
		Props  map[string]any `json:"props"`
		Params struct {
			Props []struct {
				Mute           bool      `json:"mute"`
				ChannelVolumes []float64 `json:"channelVolumes"`
			} `json:"Props"`
			EnumProfile []pwProfile `json:"EnumProfile"`
			Profile     []pwProfile `json:"Profile"`
			EnumRoute   []pwRoute   `json:"EnumRoute"`
			Route       []pwRoute   `json:"Route"`
		} `json:"params"`
	} `json:"info"`
	Props    map[string]any `json:"props"`
	Metadata []struct {
		Subject int    `json:"subject"`
		Key     string `json:"key"`
		Value   any    `json:"value"`
	} `json:"metadata"`
}

// soundCard is a PipeWire device: a sound card, a USB headset, a Bluetooth one.
type soundCard struct {
	ID          int
	Name        string // PipeWire's device.name, which stays the same while the card is there
	Description string
	Profiles    []pwProfile
	Profile     int
	Routes      []pwRoute // the sockets it offers
	Now         []pwRoute // those in use, one for each of its devices
}

// soundState is all PipeWire tells that this page shows.
type soundState struct {
	All          []soundDevice
	Sink, Source string
	Cards        map[int]soundCard
}

func number(m map[string]any, key string) int {
	switch v := m[key].(type) {
	case float64:
		return int(v)
	case string:
		n, _ := strconv.Atoi(v)
		return n
	}
	return 0
}

// devices reads PipeWire's speakers, microphones, cards and streams, and the
// names of the default ones.
func (p sound) devices(ctx context.Context) (s soundState, err error) {
	out, err := p.h.Run(ctx, "", "pw-dump")
	if err != nil {
		return s, Errorf("", "sound is not available in this session: %s", strings.TrimPrefix(err.Error(), "pw-dump: "))
	}
	var objects []pwObject
	if err := json.Unmarshal([]byte(out), &objects); err != nil {
		return s, err
	}
	s.Cards = map[int]soundCard{}
	targets := map[int]string{}
	for _, o := range objects {
		switch o.Type {
		case "PipeWire:Interface:Device":
			if o.Info == nil || prop(o.Info.Props, "media.class") != "Audio/Device" {
				continue
			}
			c := soundCard{ID: o.ID, Name: prop(o.Info.Props, "device.name"), Profile: -1, Routes: o.Info.Params.EnumRoute, Now: o.Info.Params.Route,
				Description: cmp.Or(prop(o.Info.Props, "device.description"), prop(o.Info.Props, "device.nick"), prop(o.Info.Props, "device.name"))}
			for _, f := range o.Info.Params.EnumProfile {
				if f.Available != "no" {
					c.Profiles = append(c.Profiles, f)
				}
			}
			if len(o.Info.Params.Profile) > 0 {
				c.Profile = o.Info.Params.Profile[0].Index
			}
			s.Cards[o.ID] = c
		case "PipeWire:Interface:Node":
			if o.Info == nil {
				continue
			}
			props := o.Info.Props
			class := prop(props, "media.class")
			d := soundDevice{ID: o.ID, Name: prop(props, "node.name"), Description: prop(props, "node.description"),
				Card: number(props, "device.id"), CardIndex: number(props, "card.profile.device"), Bus: prop(props, "device.bus"),
				Target: prop(props, "target.object")}
			switch class {
			case "Audio/Sink":
				d.Output = true
			case "Audio/Source":
			case "Stream/Output/Audio", "Stream/Input/Audio":
				d.Stream, d.Output = true, class == "Stream/Output/Audio"
				d.App = cmp.Or(prop(props, "application.name"), prop(props, "application.process.binary"), d.Name)
				d.Description = cmp.Or(prop(props, "media.name"), d.App)
				if props["stream.monitor"] == true || prop(props, "stream.monitor") == "true" {
					continue // a level meter, as another settings page's
				}
			default:
				continue
			}
			d.Description = cmp.Or(d.Description, d.Name, "Device name not found")
			loudest := 0.0
			for _, props := range o.Info.Params.Props {
				d.Mute = d.Mute || props.Mute
				if len(props.ChannelVolumes) > 0 {
					d.channels = props.ChannelVolumes
				}
			}
			for _, v := range d.channels {
				loudest = max(loudest, v)
			}
			// PipeWire keeps the cube of what people hear as the volume.
			d.Volume = strconv.Itoa(int(math.Round(math.Cbrt(loudest) * 100)))
			if len(d.channels) == 2 {
				d.Balance = strconv.Itoa(balance(d.channels))
			}
			s.All = append(s.All, d)
		case "PipeWire:Interface:Metadata":
			if prop(o.Props, "metadata.name") != "default" {
				continue
			}
			for _, m := range o.Metadata {
				switch m.Key {
				case "default.audio.sink":
					v, _ := m.Value.(map[string]any)
					s.Sink = prop(v, "name")
				case "default.audio.source":
					v, _ := m.Value.(map[string]any)
					s.Source = prop(v, "name")
				case "target.object":
					switch v := m.Value.(type) {
					case string:
						targets[m.Subject] = v
					case map[string]any:
						targets[m.Subject] = prop(v, "name")
					}
				}
			}
		}
	}
	for i, d := range s.All {
		if t, ok := targets[d.ID]; ok && d.Stream {
			s.All[i].Target = t
		}
	}
	return s, nil
}

// balance is where two channels' volumes put the sound: -100 all left, 100 all right.
func balance(ch []float64) int {
	l, r := math.Cbrt(ch[0]), math.Cbrt(ch[1])
	switch {
	case l == r || l == 0 && r == 0:
		return 0
	case r < l:
		return -int(math.Round((1 - r/l) * 100))
	default:
		return int(math.Round((1 - l/r) * 100))
	}
}

// channels are the two volumes PipeWire keeps for a volume and a balance.
func channels(volume, balance int) [2]float64 {
	v := float64(volume) / 100
	l, r := v, v
	if balance > 0 {
		l = v * (1 - float64(balance)/100)
	} else if balance < 0 {
		r = v * (1 + float64(balance)/100)
	}
	return [2]float64{l * l * l, r * r * r}
}

// sockets are the card's routes for a node: speakers, headphones, line out.
func (c soundCard) sockets(d soundDevice) (all []pwRoute, now string) {
	direction := map[bool]string{true: "Output", false: "Input"}[d.Output]
	for _, r := range c.Routes {
		if r.Direction == direction && (len(r.Devices) == 0 || slices.Contains(r.Devices, d.CardIndex)) {
			all = append(all, r)
		}
	}
	for _, r := range c.Now {
		if r.Direction == direction && r.Device == d.CardIndex {
			now = r.Name
		}
	}
	return all, now
}

func (p sound) Read(ctx context.Context) ([]Section, error) {
	s, err := p.devices(ctx)
	if err != nil {
		return nil, err
	}
	device := func(output bool) Section {
		sec := Section{ID: "inputs", Title: "Microphones", Pick: true, Instant: true, None: "No microphone found. Connect one.", Fields: []Field{
			{ID: "default", Title: "Used for sound in", Help: "The microphone apps record from, unless they choose another", Kind: Switch},
		}}
		if output {
			sec = Section{ID: "outputs", Title: "Speakers and headphones", Pick: true, Instant: true, None: "No speakers found. Connect some.", Fields: []Field{
				{ID: "default", Title: "Used for sound out", Help: "Where apps play, unless they choose another", Kind: Switch},
			}}
		}
		sec.Fields = append(sec.Fields,
			Field{ID: "volume", Title: "Volume", Kind: Number, Unit: "%", Min: 0, Max: 150, Required: true, Slide: true},
			Field{ID: "mute", Title: "Muted", Kind: Switch},
			Field{ID: "balance", Title: "Balance", Help: "-100 is the left only, 100 the right only", Kind: Number, Min: -100, Max: 100, Required: true, Slide: true},
			Field{ID: "port", Title: map[bool]string{true: "Plays through", false: "Hears through"}[output], Kind: Choice, Required: true},
			Field{ID: "profile", Title: "Profile", Help: "How the card is used: its channels, and for a headset its quality", Kind: Choice, Required: true},
			Field{ID: "connection", Title: "Connection", Kind: Text, ReadOnly: true},
		)
		current := map[bool]string{true: s.Sink, false: s.Source}[output]
		for _, d := range s.All {
			if d.Stream || d.Output != output {
				continue
			}
			r := Record{Key: d.Name, Title: d.Description, Values: Values{"default": SwitchValue(d.Name == current), "volume": d.Volume,
				"mute": SwitchValue(d.Mute), "balance": d.Balance, "connection": soundBus(d.Bus)},
				Defaults: Values{"volume": "100", "mute": Off, "balance": "0"}}
			if d.Balance == "" {
				r.Lacks = append(r.Lacks, "balance")
			}
			c, ok := s.Cards[d.Card]
			sockets, now := c.sockets(d)
			if len(sockets) > 1 {
				r.Values["port"] = now
				r.Options = map[string][]Option{"port": {}}
				for _, x := range sockets {
					title := cmp.Or(x.Description, x.Name)
					switch x.Available {
					case "no":
						title += " (unplugged)"
					}
					r.Options["port"] = append(r.Options["port"], Option{Value: x.Name, Title: title})
				}
			} else {
				r.Lacks = append(r.Lacks, "port")
			}
			if ok && len(c.Profiles) > 1 {
				if r.Options == nil {
					r.Options = map[string][]Option{}
				}
				for _, f := range c.Profiles {
					r.Options["profile"] = append(r.Options["profile"], Option{Value: f.Name, Title: cmp.Or(f.Description, f.Name)})
					if f.Index == c.Profile {
						r.Values["profile"] = f.Name
					}
				}
			} else {
				r.Lacks = append(r.Lacks, "profile")
			}
			title := "Play a test sound"
			help := "A short tone, the left side, then the right"
			if !output {
				title, help = "Test", "Records for 3 seconds, then plays it back"
			}
			r.Actions = []Action{{ID: "test", Title: title, Help: help, Long: !output}}
			sec.Records = append(sec.Records, r)
		}
		slices.SortStableFunc(sec.Records, func(a, b Record) int {
			return strings.Compare(map[bool]string{true: "0", false: "1"}[a.Values["default"] == On]+a.Title, map[bool]string{true: "0", false: "1"}[b.Values["default"] == On]+b.Title)
		})
		return sec
	}
	stream := func(output bool) Section {
		sec := Section{ID: "recording", Title: "Apps recording", List: true, Each: true, Instant: true, None: "No app is recording."}
		to, field := "Microphone", "device"
		if output {
			sec = Section{ID: "playing", Title: "Apps playing", List: true, Each: true, Instant: true, None: "No app is playing sound."}
			to = "Plays on"
		}
		options := []Option{{Value: "", Title: "The one used for sound"}}
		for _, d := range s.All {
			if !d.Stream && d.Output == output {
				options = append(options, Option{Value: d.Name, Title: d.Description})
			}
		}
		sec.Fields = []Field{
			{ID: "volume", Title: "Volume", Kind: Number, Unit: "%", Min: 0, Max: 150, Required: true, Slide: true},
			{ID: "mute", Title: "Muted", Kind: Switch},
			{ID: field, Title: to, Kind: Choice, Options: options},
		}
		for _, d := range s.All {
			if !d.Stream || d.Output != output {
				continue
			}
			title := d.App
			if d.Description != d.App {
				title += ": " + d.Description
			}
			sec.Records = append(sec.Records, Record{Key: strconv.Itoa(d.ID), Title: title,
				Values: Values{"volume": d.Volume, "mute": SwitchValue(d.Mute), field: d.Target}})
		}
		return sec
	}
	// Every card with a choice of profile, as KDE lists them: a card set to Off has
	// no speaker nor microphone left above, and only here can it be set back.
	cards := Section{ID: "cards", Title: "Sound cards", Help: "How each card is used. A card set to Off plays and records nothing until it is set again here",
		List: true, Each: true, Instant: true, None: "No sound card found.", Fields: []Field{
			{ID: "profile", Title: "Profile", Help: "Its channels, and for a headset its quality", Kind: Choice, Required: true}}}
	for _, c := range s.Cards {
		if c.Name == "" || len(c.Profiles) < 2 {
			continue
		}
		r := Record{Key: c.Name, Title: c.Description, Values: Values{}, Options: map[string][]Option{}}
		for _, f := range c.Profiles {
			r.Options["profile"] = append(r.Options["profile"], Option{Value: f.Name, Title: cmp.Or(f.Description, f.Name)})
			if f.Index == c.Profile {
				r.Values["profile"] = f.Name
			}
		}
		cards.Records = append(cards.Records, r)
	}
	slices.SortFunc(cards.Records, func(a, b Record) int { return strings.Compare(a.Title+a.Key, b.Title+b.Key) })
	hearing := Section{ID: "hearing", Title: "Hearing", Export: true, Fields: []Field{
		{ID: "mono", Title: "Mono sound", Help: "Both ears hear everything: the left and right sides played together", Kind: Switch},
	}, Records: single(Values{"mono": SwitchValue(p.mono(ctx))})}
	return []Section{device(true), device(false), stream(true), stream(false), cards, hearing}, nil
}

// monoSetting is WirePlumber's: every speaker plays left and right together.
const monoSetting = "node.features.audio.mono"

// mono says whether sound is played in mono: wpctl says "Value: true".
func (p sound) mono(ctx context.Context) bool {
	out, err := p.h.Run(ctx, "", "wpctl", "settings", monoSetting)
	return err == nil && strings.Contains(out, "Value: true")
}

func soundBus(bus string) string {
	switch bus {
	case "usb":
		return "USB"
	case "bluetooth":
		return "Bluetooth"
	case "pci", "isa", "":
		return "Built in"
	}
	return bus
}

func (p sound) Apply(ctx context.Context, c Change) (*Request, error) {
	if c.Section == "hearing" {
		if c.Action != "" {
			return nil, wrongRequest(c)
		}
		// Saved, so that it holds after the next login too.
		_, err := p.h.Run(ctx, "", "wpctl", "settings", "--save", monoSetting, strconv.FormatBool(c.Values["mono"] == On))
		return nil, err
	}
	s, err := p.devices(ctx)
	if err != nil {
		return nil, err
	}
	run := func(name string, args ...string) error { _, err := p.h.Run(ctx, "", name, args...); return err }
	// profile sets a card's profile by its name.
	profile := func(card soundCard, name string) error {
		for _, f := range card.Profiles {
			if f.Name == name {
				return run("wpctl", "set-profile", strconv.Itoa(card.ID), strconv.Itoa(f.Index))
			}
		}
		return Errorf("profile", "the card has no such profile")
	}
	if c.Section == "cards" {
		if c.Action != "" {
			return nil, wrongRequest(c)
		}
		for _, card := range s.Cards {
			if card.Name == c.Key && card.Name != "" {
				if !c.Changed("profile") {
					return nil, nil
				}
				return nil, profile(card, c.Values["profile"])
			}
		}
		return nil, Errorf("", "%s is not here now", c.Key)
	}
	var d *soundDevice
	for i, x := range s.All {
		if c.Section == "playing" || c.Section == "recording" {
			if x.Stream && strconv.Itoa(x.ID) == c.Key {
				d = &s.All[i]
			}
		} else if !x.Stream && x.Name == c.Key && x.Output == (c.Section == "outputs") {
			d = &s.All[i]
		}
	}
	if d == nil {
		return nil, Errorf("", "%s is not here now", c.Key)
	}
	id := strconv.Itoa(d.ID)
	if c.Action == "test" {
		return nil, p.test(ctx, c, *d)
	}
	if c.Action != "" {
		return nil, wrongRequest(c)
	}
	if c.Changed("default") {
		if c.Values["default"] != On {
			return nil, Errorf("default", "choose another one to be used instead")
		}
		if err := run("wpctl", "set-default", id); err != nil {
			return nil, err
		}
	}
	if c.Changed("volume") || c.Changed("balance") {
		volume, err := strconv.Atoi(c.Values["volume"])
		if err != nil {
			return nil, Errorf("volume", "the volume is a number of percent")
		}
		if d.Balance != "" {
			b, err := strconv.Atoi(cmp.Or(c.Values["balance"], "0"))
			if err != nil || b < -100 || b > 100 {
				return nil, Errorf("balance", "the balance is from -100 to 100")
			}
			ch := channels(volume, b)
			if err := run("pw-cli", "set-param", id, "Props", fmt.Sprintf("{ channelVolumes: [ %g, %g ] }", ch[0], ch[1])); err != nil {
				return nil, err
			}
		} else if err := run("wpctl", "set-volume", id, strconv.Itoa(volume)+"%"); err != nil {
			return nil, err
		}
	}
	if c.Changed("mute") {
		if err := run("wpctl", "set-mute", id, map[string]string{On: "1", Off: "0"}[c.Values["mute"]]); err != nil {
			return nil, err
		}
	}
	if c.Changed("device") {
		// WirePlumber moves a stream to the device its target names; none is the default.
		value := `""`
		if t := c.Values["device"]; t != "" {
			value = strconv.Quote(t)
		}
		if err := run("pw-metadata", id, "target.object", value, "Spa:String:JSON"); err != nil {
			return nil, err
		}
	}
	card := s.Cards[d.Card]
	if c.Changed("profile") {
		if err := profile(card, c.Values["profile"]); err != nil {
			return nil, err
		}
	}
	if c.Changed("port") {
		sockets, _ := card.sockets(*d)
		index := -1
		for _, r := range sockets {
			if r.Name == c.Values["port"] {
				index = r.Index
			}
		}
		if index < 0 {
			return nil, Errorf("port", "the device has no such socket")
		}
		route := fmt.Sprintf("{ index: %d, device: %d, save: true }", index, d.CardIndex)
		if err := run("pw-cli", "set-param", strconv.Itoa(d.Card), "Route", route); err != nil {
			return nil, err
		}
	}
	return nil, nil
}

// test plays a tone on a speaker, the left side then the right; or records from a
// microphone for a while and plays that back on the speakers used.
func (p sound) test(ctx context.Context, c Change, d soundDevice) error {
	dir, err := os.MkdirTemp("", "sound-test")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	file := filepath.Join(dir, "test.wav")
	if d.Output {
		if err := os.WriteFile(file, testTone(), 0o600); err != nil {
			return err
		}
		_, err := p.h.Run(ctx, "", "pw-play", "--target", d.Name, file)
		return err
	}
	say := func(s string) {
		if c.Output != nil {
			fmt.Fprintln(c.Output, s)
		}
	}
	say("Speak now: recording for 3 seconds…")
	listen, stop := context.WithTimeout(ctx, recordTime)
	_, err = p.h.Run(listen, "", "pw-record", "--target", d.Name, file)
	stop()
	if info, statErr := os.Stat(file); statErr != nil || info.Size() <= 44 {
		return cmp.Or(err, Errorf("", "nothing was heard from %s", d.Description))
	}
	say("Playing it back…")
	_, err = p.h.Run(ctx, "", "pw-play", file)
	return err
}

var recordTime = 3 * time.Second

// testTone is a WAV file: half a second of a soft tone on the left, then on the right.
func testTone() []byte {
	const rate, part = 48000, 24000
	var samples bytes.Buffer
	for side := range 2 {
		for i := range part {
			fade := math.Min(1, math.Min(float64(i), float64(part-i))/2400)
			v := int16(math.Sin(2*math.Pi*440*float64(i)/rate) * 8000 * fade)
			l, r := v, int16(0)
			if side == 1 {
				l, r = 0, v
			}
			binary.Write(&samples, binary.LittleEndian, [2]int16{l, r})
		}
	}
	var out bytes.Buffer
	out.WriteString("RIFF")
	binary.Write(&out, binary.LittleEndian, uint32(36+samples.Len()))
	out.WriteString("WAVEfmt ")
	binary.Write(&out, binary.LittleEndian, struct {
		Size                 uint32
		Format, Channels     uint16
		Rate, Bytes          uint32
		Align, BitsPerSample uint16
	}{16, 1, 2, rate, rate * 4, 4, 16})
	out.WriteString("data")
	binary.Write(&out, binary.LittleEndian, uint32(samples.Len()))
	out.Write(samples.Bytes())
	return out.Bytes()
}
