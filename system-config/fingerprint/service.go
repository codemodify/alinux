package fingerprint

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"slices"
)

// Socket is where the service answers.
const Socket = "/run/system-fingerprint/socket"

// Request is one question on a connection, as a line of JSON; the answers follow it.
type Request struct {
	Op     string `json:"op"` // status, enroll, verify, delete
	Finger string `json:"finger,omitempty"`
	User   *int   `json:"user,omitempty"` // whose; root's to give, the asker's own otherwise
}

// Reply is one answer: enroll gives a reply for each touch kept, then one that is Done.
type Reply struct {
	Readers []string `json:"readers,omitempty"` // every reader found, as people read it
	Reader  string   `json:"reader,omitempty"`  // the one in use; "" for none
	Fingers []string `json:"fingers,omitempty"` // enrolled on it
	Stage   int      `json:"stage,omitempty"`
	Of      int      `json:"of,omitempty"`
	Finger  string   `json:"finger,omitempty"` // the one that matched
	Done    bool     `json:"done,omitempty"`
	Error   string   `json:"error,omitempty"`
	Code    string   `json:"code,omitempty"` // no-match, no-reader, retry, denied
}

// Service answers on a socket. Its reader is used by one request at a time.
type Service struct {
	Store   Store
	Readers func() []Reader             // those found on USB
	Open    func() (Device, error)      // the reader to use, or ErrNoReader
	Peer    func(net.Conn) (int, error) // the uid of who asks
	turn    chan struct{}
}

// Serve answers each connection, until ctx is done.
func (s *Service) Serve(ctx context.Context, l net.Listener) error {
	s.turn = make(chan struct{}, 1)
	go func() { <-ctx.Done(); l.Close() }()
	for {
		c, err := l.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		go s.answer(ctx, c)
	}
}

func (s *Service) answer(ctx context.Context, c net.Conn) {
	defer c.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	in := bufio.NewReader(c)
	var r Request
	line, err := in.ReadBytes('\n')
	if err != nil || json.Unmarshal(line, &r) != nil {
		return
	}
	go func() { // the asker hung up: what it waits for is not wanted any more
		io.Copy(io.Discard, in)
		cancel()
	}()
	out := json.NewEncoder(c)
	say := func(rep Reply) { out.Encode(rep) }
	fail := func(err error) {
		rep := Reply{Error: err.Error()}
		switch {
		case errors.Is(err, ErrNoMatch):
			rep.Code = "no-match"
		case errors.Is(err, ErrNoReader):
			rep.Code = "no-reader"
		case errors.Is(err, ErrRetry):
			rep.Code = "retry"
		case errors.Is(err, errDenied):
			rep.Code = "denied"
		}
		say(rep)
	}
	uid, err := s.Peer(c)
	if err != nil {
		fail(err)
		return
	}
	if r.User != nil && *r.User != uid {
		if uid != 0 {
			fail(errDenied)
			return
		}
		uid = *r.User
	}
	if err := s.do(ctx, uid, r, say); err != nil {
		if ctx.Err() == nil {
			log.Printf("%s for %d: %v", r.Op, uid, err)
		}
		fail(err)
	}
}

var errDenied = errors.New("only root may ask about another person's fingers")

// do carries a request out, with the reader for itself.
func (s *Service) do(ctx context.Context, uid int, r Request, say func(Reply)) error {
	if r.Finger != "" && !slices.Contains(Fingers, r.Finger) {
		return errors.New("no such finger: " + r.Finger)
	}
	select {
	case s.turn <- struct{}{}:
		defer func() { <-s.turn }()
	case <-ctx.Done():
		return ctx.Err()
	}
	if r.Op == "status" {
		var found []string
		for _, rd := range s.Readers() {
			found = append(found, rd.String())
		}
		rep := Reply{Readers: found, Done: true}
		if d, err := s.Open(); err == nil {
			rep.Reader, rep.Fingers = d.Name(), s.Store.List(uid, d.Name())
			d.Close()
		}
		say(rep)
		return nil
	}
	d, err := s.Open()
	if err != nil {
		return err
	}
	defer d.Close()
	switch r.Op {
	case "enroll":
		if r.Finger == "" {
			return errors.New("which finger?")
		}
		t, err := d.Enroll(ctx, func(done int) { say(Reply{Stage: done, Of: d.Stages()}) })
		if err != nil {
			return err
		}
		// The finger enrolled again: the old one goes from a reader that keeps them, or
		// the same finger kept twice would answer with the one forgotten.
		names, templates := s.Store.Templates(uid, d.Name())
		if i := slices.Index(names, r.Finger); i >= 0 {
			if err := d.Forget(ctx, templates[i]); err != nil {
				log.Printf("enroll for %d: the old %s: %v", uid, r.Finger, err)
			}
		}
		if err := s.Store.Save(uid, r.Finger, d.Name(), t); err != nil {
			return err
		}
		say(Reply{Done: true, Finger: r.Finger})
	case "verify":
		names, templates := s.Store.Templates(uid, d.Name())
		if len(names) == 0 {
			return errors.New("no finger is enrolled")
		}
		i, err := d.Verify(ctx, templates)
		if err != nil {
			return err
		}
		say(Reply{Done: true, Finger: names[i]})
	case "delete":
		fingers := []string{r.Finger}
		if r.Finger == "" { // every one
			fingers = s.Store.List(uid, d.Name())
		}
		for _, f := range fingers {
			t, err := s.Store.Remove(uid, f)
			if err != nil {
				return err
			}
			if err := d.Forget(ctx, t); err != nil {
				return err
			}
		}
		say(Reply{Done: true})
	default:
		return errors.New("no such question: " + r.Op)
	}
	return nil
}
