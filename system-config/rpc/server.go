package rpc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os/user"
	"slices"
	"sync"
	"time"

	"github.com/codemodify/alinux/system-config/engine"
	"github.com/codemodify/alinux/system-config/settings"
	"goframework.io/networking-connections/peer"
)

// Authorize decides whether a caller may make a change, and may ask the person for a
// password meanwhile.
type Authorize func(ctx context.Context, who peer.Peer, w Intent, ask func(question string) (answer []byte, ok bool)) error

// Intent is what a request would change.
type Intent struct {
	Op, Area, Section, Action string
	// Shows is an action that only shows what it finds (settings.Action.Shows).
	Shows bool
}

// Policy is who may change what. Asks and Left may be nil.
type Policy struct {
	Authorize Authorize
	// Asks says whether a change would ask the caller for a password, without asking:
	// it marks the sections and actions an interface shows them (settings.Section.Admin).
	Asks func(who peer.Peer, w Intent) bool
	// Left is how long the caller's approval still holds.
	Left func(who peer.Peer) time.Duration
}

// mark sets Admin on what asks the caller for a password, in copies: the engine
// keeps the area it gave.
func (p Policy) mark(who peer.Peer, a *settings.Area) {
	if p.Asks == nil {
		return
	}
	a.Sections = slices.Clone(a.Sections)
	for i := range a.Sections {
		s := &a.Sections[i]
		s.Actions = slices.Clone(s.Actions)
		s.Admin = p.Asks(who, Intent{Op: "apply", Area: a.ID, Section: s.ID})
		for j := range s.Actions {
			s.Actions[j].Admin = p.Asks(who, Intent{Op: "apply", Area: a.ID, Section: s.ID, Action: s.Actions[j].ID, Shows: s.Actions[j].Shows})
		}
		s.Records = slices.Clone(s.Records)
		for k := range s.Records {
			r := &s.Records[k]
			r.Actions = slices.Clone(r.Actions)
			for j := range r.Actions {
				r.Actions[j].Admin = p.Asks(who, Intent{Op: "apply", Area: a.ID, Section: s.ID, Action: r.Actions[j].ID, Shows: r.Actions[j].Shows})
			}
		}
	}
}

// Serve answers connections until the listener closes. Anyone on the machine may
// read; every change asks authorize.
func Serve(listener net.Listener, e *engine.Engine, authorize Authorize) error {
	return ServeWith(listener, e, Policy{Authorize: authorize})
}

// ServeWith is Serve with the whole policy.
func ServeWith(listener net.Listener, e *engine.Engine, p Policy) error {
	slots := make(chan struct{}, 32)
	watchers := &watchers{of: map[string]int{}}
	for {
		c, err := listener.Accept()
		if err != nil {
			return err
		}
		select {
		case slots <- struct{}{}:
			go func() {
				defer c.Close()
				// Who watches stays long, and must not keep others out.
				leave := sync.OnceFunc(func() { <-slots })
				defer leave()
				handle(c, e, p, watchers, leave)
			}()
		default:
			c.Close()
		}
	}
}

// watchers counts the open watches of each user, as anyone may start one.
type watchers struct {
	mu sync.Mutex
	of map[string]int
}

const watchesEach = 16

func (w *watchers) enter(uid string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.of[uid] >= watchesEach {
		return false
	}
	w.of[uid]++
	return true
}

func (w *watchers) leave(uid string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.of[uid]--; w.of[uid] == 0 {
		delete(w.of, uid)
	}
}

// watch sends an area now and after each change, until the interface hangs up.
func watch(c net.Conn, e *engine.Engine, area string, out *progress, mark func(*settings.Area)) error {
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	go func() {
		_, _ = c.Read(make([]byte, 1)) // nothing more is said on this side
		stop()
	}()
	err := e.Watch(ctx, area, func(a settings.Area) {
		mark(&a)
		if out.send(reply{Areas: []settings.Area{a}}) != nil {
			stop()
		}
	})
	if ctx.Err() != nil {
		return nil
	}
	return err
}

func handle(c net.Conn, e *engine.Engine, p Policy, watchers *watchers, leave func()) {
	_ = c.SetReadDeadline(time.Now().Add(15 * time.Second))
	in := bufio.NewReader(io.LimitReader(c, maxRequest))
	line, err := in.ReadBytes('\n')
	if err != nil {
		return
	}
	_ = c.SetReadDeadline(time.Time{})
	out := &progress{c: c}
	ask := func(question string) ([]byte, bool) {
		if out.send(reply{Ask: question}) != nil {
			return nil, false
		}
		_ = c.SetReadDeadline(time.Now().Add(3 * time.Minute)) // long enough to type a password
		defer c.SetReadDeadline(time.Time{})
		line, err := in.ReadBytes('\n')
		var a answer
		if err != nil || json.Unmarshal(line, &a) != nil || a.Cancel {
			clear(line)
			return nil, false
		}
		clear(line)
		return a.Answer, true
	}
	var r request
	if err = json.Unmarshal(line, &r); err != nil {
		out.send(reply{Error: &settings.Error{Message: "unreadable request"}})
		return
	}
	who, err := peer.Of(c)
	if err != nil {
		return
	}
	var result reply
	if r.Op != "watch" {
		result, err = respond(who, e, p, r, out, ask)
	} else if leave(); !watchers.enter(who.UID) {
		err = settings.Errorf("", "too many programs of yours are watching settings")
	} else {
		defer watchers.leave(who.UID)
		if err = watch(c, e, r.Area, out, func(a *settings.Area) { p.mark(who, a) }); err == nil {
			return
		}
	}
	if err != nil {
		var known *settings.Error
		if !errors.As(err, &known) || known.Message != err.Error() {
			code, field := "", ""
			if known != nil {
				code, field = known.Code, known.Field
			}
			known = &settings.Error{Code: code, Field: field, Message: err.Error()}
		}
		result = reply{Error: known}
	}
	_ = out.send(result)
}

func respond(who peer.Peer, e *engine.Engine, p Policy, r request, out io.Writer, ask func(string) ([]byte, bool)) (reply, error) {
	// A change that has started is finished even if the interface goes away.
	ctx := context.Background()
	switch r.Op {
	case "areas":
		return reply{Areas: e.Areas()}, nil
	case "read":
		a, err := e.Read(ctx, r.Area)
		p.mark(who, &a)
		return reply{Areas: []settings.Area{a}}, err
	case "approval":
		if p.Left == nil {
			return reply{}, nil
		}
		return reply{Left: int(p.Left(who).Round(time.Second) / time.Second)}, nil
	case "history":
		return reply{History: e.History(), Pending: e.Pending()}, nil
	case "apply", "keep", "undo":
	default:
		return reply{}, settings.Errorf("", "unknown operation %q", r.Op)
	}
	w := Intent{Op: r.Op}
	if r.Change != nil {
		w.Area, w.Section, w.Action = r.Change.Area, r.Change.Section, r.Change.Action
		w.Shows = r.Op == "apply" && shows(ctx, e, *r.Change)
	}
	if err := p.Authorize(ctx, who, w, ask); err != nil {
		return reply{}, &settings.Error{Code: settings.Denied, Message: err.Error()}
	}
	switch r.Op {
	case "keep":
		return reply{}, e.Keep()
	case "undo":
		return reply{}, e.Undo(ctx, r.ID, r.Replace)
	}
	if r.Change == nil {
		return reply{}, settings.Errorf("", "the request has no change")
	}
	name := who.UID
	if u, err := user.LookupId(who.UID); err == nil {
		name = u.Username
	}
	pending, err := e.Apply(ctx, name, *r.Change, out)
	return reply{Pending: pending}, err
}

// progress sends what is written to it as output replies.
type progress struct {
	mu sync.Mutex
	c  net.Conn
}

func (p *progress) send(r reply) error {
	line, err := json.Marshal(r)
	if err != nil {
		line, _ = json.Marshal(reply{Error: &settings.Error{Message: err.Error()}})
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	_ = p.c.SetWriteDeadline(time.Now().Add(15 * time.Second))
	_, err = p.c.Write(append(line, '\n'))
	return err
}

// Write never fails, so that a closed interface does not stop a running change.
func (p *progress) Write(b []byte) (int, error) {
	if len(b) > 0 {
		_ = p.send(reply{Output: string(b)})
	}
	return len(b), nil
}

// shows says whether a request is of an action that only shows what it finds.
func shows(ctx context.Context, e *engine.Engine, r settings.Request) bool {
	if r.Action == "" {
		return false
	}
	a, err := e.Read(ctx, r.Area)
	if err != nil {
		return false
	}
	s, ok := a.Section(r.Section)
	if !ok {
		return false
	}
	action, ok := s.Action(r.Key, r.Action)
	return ok && action.Shows
}
