package fingerprint

import (
	"context"
	"errors"
)

// Device is a reader opened to enrol and check fingers.
type Device interface {
	// Name says what it is, for people.
	Name() string
	// Stages is how many touches enrolling takes.
	Stages() int
	// Enroll reads a finger as many times as it takes; stage is told each touch kept.
	// The template it gives is what Verify checks against; a reader that keeps fingers
	// on its chip gives its own id for it.
	Enroll(ctx context.Context, stage func(done int)) ([]byte, error)
	// Verify waits for a finger and says which of the templates it is: ErrNoMatch for
	// none of them.
	Verify(ctx context.Context, templates [][]byte) (int, error)
	// Forget takes a template away, on a reader that keeps them on its chip.
	Forget(ctx context.Context, template []byte) error
	Close() error
}

var (
	// ErrNoMatch is a finger that is none of those enrolled.
	ErrNoMatch = errors.New("the finger is not known")
	// ErrNoReader is no reader the service can drive.
	ErrNoReader = errors.New("no fingerprint reader that can be used")
	// ErrRetry is a touch the reader could not read: too short, off centre.
	ErrRetry = errors.New("the touch could not be read: again")
)
