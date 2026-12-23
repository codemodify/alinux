package fingerprint

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
)

// Client asks the service.
type Client struct{ Socket string }

// Ask sends a request and gives each reply to each, until one is Done or an error.
func (c Client) Ask(ctx context.Context, r Request, each func(Reply)) error {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", c.socket())
	if err != nil {
		return ErrNoReader // no service: no reader
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	if err := json.NewEncoder(conn).Encode(r); err != nil {
		return err
	}
	in := bufio.NewScanner(conn)
	for in.Scan() {
		var rep Reply
		if err := json.Unmarshal(in.Bytes(), &rep); err != nil {
			return err
		}
		if rep.Error != "" {
			return replyError(rep)
		}
		if each != nil {
			each(rep)
		}
		if rep.Done {
			return nil
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return errors.New("the fingerprint service went away")
}

func (c Client) socket() string {
	if c.Socket == "" {
		return Socket
	}
	return c.Socket
}

func replyError(rep Reply) error {
	switch rep.Code {
	case "no-match":
		return ErrNoMatch
	case "no-reader":
		return ErrNoReader
	case "retry":
		return ErrRetry
	}
	return errors.New(rep.Error)
}

// Status says the readers and the person's fingers.
func (c Client) Status(ctx context.Context) (Reply, error) {
	var got Reply
	err := c.Ask(ctx, Request{Op: "status"}, func(r Reply) { got = r })
	return got, err
}

// Enroll reads a finger; stage is told each touch kept.
func (c Client) Enroll(ctx context.Context, finger string, stage func(done, of int)) error {
	return c.Ask(ctx, Request{Op: "enroll", Finger: finger}, func(r Reply) {
		if !r.Done && stage != nil {
			stage(r.Stage, r.Of)
		}
	})
}

// Verify waits for a finger of the person's and names it; ErrNoMatch for another.
func (c Client) Verify(ctx context.Context) (string, error) {
	var finger string
	err := c.Ask(ctx, Request{Op: "verify"}, func(r Reply) { finger = r.Finger })
	return finger, err
}

// Delete forgets a finger, or every one for "".
func (c Client) Delete(ctx context.Context, finger string) error {
	return c.Ask(ctx, Request{Op: "delete", Finger: finger}, nil)
}
