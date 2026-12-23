package linux

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	. "github.com/codemodify/alinux/system-config/settings"
)

// testTime is how long a device's test listens to it.
var testTime = 15 * time.Second

// testAction shows what a game controller or a drawing tablet sends, as KDE's
// controller and tablet testers do.
var testAction = Action{ID: "test", Title: "Test", Long: true,
	Help: "Shows each button pressed, and where the sticks or the pen are, for 15 seconds"}

// Linux's input events, as linux/input-event-codes.h numbers them.
const (
	evKey = 1
	evAbs = 3
)

var buttonNames = map[uint16]string{
	0x110: "left button", 0x111: "right button", 0x112: "middle button",
	0x120: "trigger", 0x121: "thumb", 0x122: "thumb 2", 0x123: "top", 0x124: "top 2", 0x125: "pinkie",
	0x130: "A", 0x131: "B", 0x132: "C", 0x133: "X", 0x134: "Y", 0x135: "Z",
	0x136: "left bumper", 0x137: "right bumper", 0x138: "left trigger", 0x139: "right trigger",
	0x13a: "Select", 0x13b: "Start", 0x13c: "Home", 0x13d: "left stick", 0x13e: "right stick",
	0x140: "pen near", 0x141: "eraser near", 0x14a: "pen touching", 0x14b: "pen's first button", 0x14c: "pen's second button",
	0x220: "pad up", 0x221: "pad down", 0x222: "pad left", 0x223: "pad right",
}

var axisNames = map[uint16]string{
	0x00: "left stick x", 0x01: "left stick y", 0x02: "left trigger", 0x03: "right stick x", 0x04: "right stick y", 0x05: "right trigger",
	0x10: "pad x", 0x11: "pad y", 0x18: "pressure", 0x19: "distance", 0x1a: "tilt x", 0x1b: "tilt y", 0x1c: "tool width",
}

// tabletAxisNames are the same axes as a tablet means them.
var tabletAxisNames = map[uint16]string{0x00: "x", 0x01: "y", 0x02: "z", 0x05: "turn"}

// test listens to a device for a while, and tells what it sends.
func (p peripherals) test(ctx context.Context, c Change) error {
	i := slices.IndexFunc(p.list(ctx), func(d inputDevice) bool { return fileName(d.Kind, d.Name) == c.Key })
	if i < 0 {
		return Errorf("", "%s is not plugged in now", c.Key)
	}
	d := p.list(ctx)[i]
	f, err := os.Open(p.h.path(filepath.Join("dev/input", filepath.Base(d.Event))))
	if err != nil {
		return Errorf("", "%s can not be listened to: %v", d.Name, err)
	}
	ctx, stop := context.WithTimeout(ctx, testTime)
	defer stop()
	go func() { <-ctx.Done(); f.Close() }() // ends a read that waits
	out := c.Output
	if out == nil {
		out = io.Discard
	}
	fmt.Fprintf(out, "Listening to %s for %d seconds: press its buttons, move its sticks or its pen.\n", d.Name, int(testTime/time.Second))
	names := axisNames
	if d.Kind == "tablet" {
		names = map[uint16]string{}
		for k, v := range axisNames {
			names[k] = v
		}
		for k, v := range tabletAxisNames {
			names[k] = v
		}
	}
	events := make(chan [3]int32)
	go func() {
		defer close(events)
		size := strconv.IntSize/8*2 + 8 // the time, then type, code and value
		buf := make([]byte, size)
		for {
			if _, err := io.ReadFull(f, buf); err != nil {
				return
			}
			e := buf[size-8:]
			select {
			case events <- [3]int32{int32(binary.NativeEndian.Uint16(e)), int32(binary.NativeEndian.Uint16(e[2:])), int32(binary.NativeEndian.Uint32(e[4:]))}:
			case <-ctx.Done():
				return
			}
		}
	}()
	axes := map[uint16]int32{}
	moved := false
	tell := func() {
		if !moved {
			return
		}
		moved = false
		var parts []string
		for _, code := range slices.Sorted(func(yield func(uint16) bool) {
			for k := range axes {
				if !yield(k) {
					return
				}
			}
		}) {
			name := names[code]
			if name == "" {
				name = fmt.Sprintf("axis %d", code)
			}
			parts = append(parts, fmt.Sprintf("%s %d", name, axes[code]))
		}
		fmt.Fprintln(out, strings.Join(parts, ", "))
	}
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case e, ok := <-events:
			if !ok {
				tell()
				fmt.Fprintln(out, "Done.")
				return nil
			}
			kind, code, value := e[0], uint16(e[1]), e[2]
			switch kind {
			case evKey:
				name := buttonNames[code]
				if name == "" {
					name = fmt.Sprintf("button %d", code)
				}
				switch value {
				case 1:
					fmt.Fprintln(out, "Pressed: "+name)
				case 0:
					fmt.Fprintln(out, "Let go: "+name)
				}
			case evAbs:
				if axes[code] != value {
					axes[code], moved = value, true
				}
			}
		case <-tick.C:
			tell()
		}
	}
}
