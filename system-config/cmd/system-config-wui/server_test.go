package main

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/codemodify/alinux/system-config/engine"
	"github.com/codemodify/alinux/system-config/rpc"
	. "github.com/codemodify/alinux/system-config/settings"
)

// clock is a part with one setting, and one that asks for a password first.
type clock struct {
	mu   sync.Mutex
	zone string
	ask  func(ctx context.Context, question string) ([]byte, bool)
}

func (c *clock) About() Area { return Area{ID: "time", Title: "Date and time"} }

func (c *clock) Read(context.Context) ([]Section, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return []Section{{ID: "clock", Title: "Clock", Fields: []Field{{ID: "zone", Title: "Time zone", Kind: Choice, Required: true, Options: Options("UTC", "Europe/Paris")}},
		Records: []Record{{Values: Values{"zone": c.zone}}}}}, nil
}

func (c *clock) Apply(_ context.Context, ch Change) (*Request, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if ch.Values["zone"] == "Europe/Paris" {
		c.zone = "Europe/Paris"
	}
	return nil, nil
}

// asking is a service whose changes first ask for a password, as the machine's do.
type asking struct {
	rpc.Service
	s *server
}

func (a asking) Apply(ctx context.Context, r Request, progress func(string)) (*engine.Pending, error) {
	answer, ok := a.s.ask(ctx, "the administrator's password")
	if !ok || string(answer) != "secret" {
		return nil, &Error{Code: Denied, Message: "not allowed"}
	}
	progress("allowed")
	return a.Service.Apply(ctx, r, progress)
}

// Approval holds for three more minutes.
func (asking) Approval(context.Context) (time.Duration, error) { return 3 * time.Minute, nil }

func TestPage(t *testing.T) {
	part := &clock{zone: "UTC"}
	e, err := engine.New(t.TempDir(), part)
	if err != nil {
		t.Fatal(err)
	}
	s := &server{}
	s.service = asking{rpc.Local{Engine: e}, s}
	l := httptest.NewUnstartedServer(nil)
	key := make([]byte, 32)
	h, launch, err := page(s, l.Listener.Addr().String(), key)
	if err != nil {
		t.Fatal(err)
	}
	l.Config.Handler = h
	l.Start()
	defer l.Close()
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar}

	// Without the link, nothing.
	if r, err := c.Get(l.URL + "/api/areas"); err != nil || r.StatusCode != http.StatusUnauthorized {
		t.Fatal("no sign-in needed", r.Status, err)
	}
	link, _ := launch.Link(l.URL + "/")
	if r, err := c.Get(link); err != nil || r.StatusCode != http.StatusOK {
		t.Fatal("the link does not sign in", err)
	}
	if r, err := c.Get(l.URL + "/"); err != nil {
		t.Fatal(err)
	} else if text, _ := io.ReadAll(r.Body); !strings.Contains(string(text), "app.js") {
		t.Fatal("not the page:", string(text))
	}
	// Another site's page is refused, even signed in.
	req, _ := http.NewRequest("POST", l.URL+"/api/keep", nil)
	req.Header.Set("Origin", "https://example.com")
	if r, err := c.Do(req); err != nil || r.StatusCode == http.StatusOK {
		t.Fatal("another site's page was let in")
	}

	var areas struct{ Areas []Area }
	if r, err := c.Get(l.URL + "/api/areas"); err != nil {
		t.Fatal(err)
	} else if json.NewDecoder(r.Body).Decode(&areas); len(areas.Areas) != 1 || areas.Areas[0].ID != "time" {
		t.Fatal(areas)
	}

	// The change asks for a password; the page answers.
	body, _ := json.Marshal(Request{Area: "time", Section: "clock", Values: Values{"zone": "Europe/Paris"}})
	r, err := c.Post(l.URL+"/api/apply", "application/json", strings.NewReader(string(body)))
	if err != nil {
		t.Fatal(err)
	}
	var heard []map[string]any
	for lines := bufio.NewScanner(r.Body); lines.Scan(); {
		var m map[string]any
		json.Unmarshal(lines.Bytes(), &m)
		heard = append(heard, m)
		if q, ok := m["question"]; ok {
			if q != "the administrator's password" {
				t.Fatal(q)
			}
			a, _ := json.Marshal(answer{ID: int(m["id"].(float64)), Answer: "secret", OK: true})
			if r, err := c.Post(l.URL+"/api/answer", "application/json", strings.NewReader(string(a))); err != nil || r.StatusCode != http.StatusOK {
				t.Fatal("the answer was not taken", err)
			}
		}
	}
	last := heard[len(heard)-1]
	if len(heard) != 3 || heard[1]["progress"] != "allowed" || last["done"] != true || last["error"] != nil {
		t.Fatal(heard)
	}
	if part.zone != "Europe/Paris" {
		t.Fatal("not changed")
	}

	// The page follows the area.
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	w, _ := http.NewRequestWithContext(ctx, "GET", l.URL+"/api/watch?area="+url.QueryEscape("time"), nil)
	r, err = c.Do(w)
	if err != nil || r.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatal(err, r.Header)
	}
	line, _ := bufio.NewReader(r.Body).ReadString('\n')
	var shown Area
	if json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &shown); shown.Sections[0].Records[0].Values["zone"] != "Europe/Paris" {
		t.Fatal(line)
	}

	var history struct{ Entries []map[string]any }
	if r, err := c.Get(l.URL + "/api/history"); err != nil {
		t.Fatal(err)
	} else if json.NewDecoder(r.Body).Decode(&history); len(history.Entries) != 1 || history.Entries[0]["undoable"] != true {
		t.Fatal(history)
	}

	// What is set and not applied, as the command that does the same.
	var command struct{ Text string }
	if r, err := c.Post(l.URL+"/api/command", "application/json", strings.NewReader(`{"area":"time","held":{"clock/":{"zone":"UTC"}}}`)); err != nil {
		t.Fatal(err)
	} else if json.NewDecoder(r.Body).Decode(&command); command.Text != "system-config set time/clock zone=UTC" {
		t.Errorf("the command is %q", command.Text)
	}
	var approval struct{ Left int }
	if r, err := c.Get(l.URL + "/api/approval"); err != nil {
		t.Fatal(err)
	} else if json.NewDecoder(r.Body).Decode(&approval); approval.Left != 180 {
		t.Errorf("the approval holds %d s", approval.Left)
	}
}
