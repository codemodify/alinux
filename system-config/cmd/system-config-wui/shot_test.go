package main

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/codemodify/alinux/system-config/engine"
	"github.com/codemodify/alinux/system-config/rpc"
	. "github.com/codemodify/alinux/system-config/settings"
)

// sample is a page of each kind of section, for pictures.
type sample struct {
	mu     sync.Mutex
	values map[string]Values
}

func (s *sample) About() Area {
	return Area{ID: "devices", Title: "Keyboard, mouse and screens", Help: "A sample of every kind of section", GroupTitle: "This Machine",
		Related: []Related{{ID: "cursor", Title: "Pointer"}, {ID: "accessibility", Title: "Accessibility"}}}
}

func (s *sample) Read(context.Context) ([]Section, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v := func(key string) Values {
		out := Values{}
		for k, x := range s.values[key] {
			out[k] = x
		}
		return out
	}
	return []Section{
		{ID: "keys", Title: "Keyboard", Fields: []Field{
			{ID: "numlock", Title: "Num Lock at start", Kind: Choice, Required: true, Options: Titled("on", "Turned on", "off", "Turned off", "last", "As it was last time")},
			{ID: "repeat", Title: "Key repeat", Kind: Switch},
			{ID: "delay", Title: "Delay", Kind: Number, Unit: "ms", Min: 100, Max: 2000, Required: true, Beside: true},
			{ID: "rate", Title: "Rate", Kind: Number, Unit: "repeats/s", Min: 1, Max: 100, Required: true, Beside: true},
			{ID: "try", Title: "Test area", Help: "Type here to test the settings", Kind: Try}},
			Records: []Record{{Values: v("keys")}}},
		{ID: "screens", Title: "Screens", List: true, Pick: true, Arrange: true, Admin: true, Fields: []Field{
			{ID: "kind", Title: "Kind", Kind: Text, ReadOnly: true},
			{ID: "on", Title: "On", Kind: Switch},
			{ID: "main", Title: "Main screen", Kind: Switch},
			{ID: "x", Title: "Left", Kind: Number, Min: -9999, Max: 9999, Hidden: true},
			{ID: "y", Title: "Top", Kind: Number, Min: -9999, Max: 9999, Hidden: true}},
			Records: []Record{{Key: "eDP-1", Title: "Laptop (eDP-1)", Values: v("eDP-1")}, {Key: "DP-1", Title: "Desk (DP-1)", Values: v("DP-1")}},
			Actions: []Action{{ID: "identify", Title: "Identify"}}},
		{ID: "playing", Title: "Apps playing", List: true, Each: true, Instant: true, Fields: []Field{
			{ID: "volume", Title: "Volume", Kind: Number, Unit: "%", Max: 150, Required: true, Slide: true},
			{ID: "out", Title: "Plays on", Kind: Choice, Required: true, Options: Titled("speakers", "Speakers", "phones", "Headphones")}},
			Records: []Record{{Key: "music", Title: "Music player", Values: v("music")}}},
		{ID: "nearby", Title: "Nearby", List: true, Fields: []Field{{ID: "kind", Title: "Kind", Kind: Text, ReadOnly: true}, {ID: "signal", Title: "Signal", Kind: Text, ReadOnly: true}},
			Records: []Record{{Key: "p", Title: "Phone", Values: Values{"kind": "Phone", "signal": "Strong"}, Actions: []Action{{ID: "pair", Title: "Pair and connect", Long: true, Admin: true}}}}},
	}, nil
}

func (s *sample) Apply(_ context.Context, c Change) (*Request, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := c.Key
	if key == "" {
		key = c.Section
	}
	for k, x := range c.Values {
		s.values[key][k] = x
	}
	return nil, nil
}

// TestShot takes a picture of the page in a browser with no screen, into $SHOTS.
func TestShot(t *testing.T) {
	folder := os.Getenv("SHOTS")
	browser, err := exec.LookPath("chromium")
	if folder == "" || err != nil {
		t.Skip("SHOTS and chromium are needed")
	}
	part := &sample{values: map[string]Values{
		"keys":  {"numlock": "last", "repeat": "on", "delay": "600", "rate": "25"},
		"eDP-1": {"kind": "Built in", "on": "on", "main": "on", "x": "0", "y": "0", "width": "1920", "height": "1080"},
		"DP-1":  {"kind": "Plugged in", "on": "on", "main": "off", "x": "1920", "y": "0", "width": "2560", "height": "1440"},
		"music": {"volume": "80", "out": "speakers"}}}
	e, err := engine.New(t.TempDir(), part)
	if err != nil {
		t.Fatal(err)
	}
	s := &server{service: rpc.Local{Engine: e}}
	l := httptest.NewUnstartedServer(nil)
	h, launch, err := page(s, l.Listener.Addr().String(), make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	l.Config.Handler = held(h)
	l.Start()
	defer l.Close()
	link, _ := launch.Link(l.URL + "/")
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, browser, "--headless=new", "--hide-scrollbars", "--no-sandbox", "--disable-gpu", "--disable-dev-shm-usage", "--user-data-dir="+t.TempDir(),
		"--window-size=1200,1300", "--timeout=5000", "--screenshot="+filepath.Join(folder, "web-settings.png"), link).CombinedOutput()
	if err != nil {
		t.Fatal(err, string(out))
	}
	t.Log(string(out))
}

// held makes the page wait for a slow picture, so that the browser, which takes the
// picture once the page has loaded, takes it after the page has read and drawn the
// settings.
func held(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/watch" { // a stream, sent as it comes
			h.ServeHTTP(w, r)
			return
		}
		if r.URL.Path == "/shot-wait" {
			time.Sleep(4 * time.Second)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		out := httptest.NewRecorder()
		h.ServeHTTP(out, r)
		body := out.Body.Bytes()
		if strings.HasPrefix(out.Header().Get("Content-Type"), "text/html") {
			body = bytes.Replace(body, []byte("</body>"), []byte(`<img src="/shot-wait" alt="" hidden></body>`), 1)
			out.Header().Del("Content-Length")
		}
		for k, v := range out.Header() {
			w.Header()[k] = v
		}
		w.WriteHeader(out.Code)
		w.Write(body)
	})
}
