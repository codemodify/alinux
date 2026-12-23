package fingerprint

import (
	"context"
	"sync"
)

// Virtual is a reader that is not there: each touch is a name given by Touch (root's
// "system-fingerprint touch NAME"), and a finger is its name. For tests, in VMs, where no
// reader can be plugged in; the service has one only where its file says so.
type Virtual struct {
	mu      sync.Mutex
	waiting []chan string
}

// VirtualFile turns the virtual reader on: tests write it.
const VirtualFile = "/etc/system-fingerprint/virtual"

func NewVirtual() *Virtual { return &Virtual{} }

// Touch is a finger on the reader: whoever waits gets it; none waiting, it is lost.
func (v *Virtual) Touch(name string) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	if len(v.waiting) == 0 {
		return false
	}
	c := v.waiting[0]
	v.waiting = v.waiting[1:]
	c <- name
	return true
}

// Waiting is how many wait for a touch.
func (v *Virtual) Waiting() int {
	v.mu.Lock()
	defer v.mu.Unlock()
	return len(v.waiting)
}

func (v *Virtual) touch(ctx context.Context) (string, error) {
	c := make(chan string, 1)
	v.mu.Lock()
	v.waiting = append(v.waiting, c)
	v.mu.Unlock()
	select {
	case name := <-c:
		return name, nil
	case <-ctx.Done():
		v.mu.Lock()
		for i, w := range v.waiting {
			if w == c {
				v.waiting = append(v.waiting[:i], v.waiting[i+1:]...)
				break
			}
		}
		v.mu.Unlock()
		select {
		case name := <-c: // touched just as it ended
			return name, nil
		default:
		}
		return "", ctx.Err()
	}
}

func (*Virtual) Name() string { return "Virtual reader" }
func (*Virtual) Stages() int  { return 3 }

func (v *Virtual) Enroll(ctx context.Context, stage func(int)) ([]byte, error) {
	first := ""
	for done := 0; done < v.Stages(); {
		name, err := v.touch(ctx)
		if err != nil {
			return nil, err
		}
		if done > 0 && name != first {
			continue // another finger: not counted
		}
		first = name
		done++
		stage(done)
	}
	return []byte(first), nil
}

func (v *Virtual) Verify(ctx context.Context, templates [][]byte) (int, error) {
	name, err := v.touch(ctx)
	if err != nil {
		return -1, err
	}
	for i, t := range templates {
		if string(t) == name {
			return i, nil
		}
	}
	return -1, ErrNoMatch
}

func (*Virtual) Forget(context.Context, []byte) error { return nil }
func (*Virtual) Close() error                         { return nil }
