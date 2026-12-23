package backup

import (
	"bufio"
	"crypto/sha256"
	"encoding/binary"
	"io"
)

// Pieces are cut where a rolling hash of the last bytes says (a gear hash, as FastCDC
// has it): about 1 MiB each, never under 256 KiB or over 4 MiB.
const (
	minPiece = 256 << 10
	maxPiece = 4 << 20
	cutMask  = 1<<20 - 1
)

// gear are the hash's 256 numbers, the same everywhere: a piece cut here is cut the
// same on any machine, so it is kept once.
var gear = func() (g [256]uint64) {
	for i := range g {
		sum := sha256.Sum256([]byte{'s', 'b', byte(i)})
		g[i] = binary.LittleEndian.Uint64(sum[:8])
	}
	return g
}()

// cutter reads a file as pieces.
type cutter struct {
	r   *bufio.Reader
	buf []byte
}

func newCutter(r io.Reader) *cutter {
	return &cutter{r: bufio.NewReaderSize(r, 1<<20), buf: make([]byte, 0, maxPiece)}
}

// next is the next piece, valid until the next call; io.EOF after the last.
func (c *cutter) next() ([]byte, error) {
	c.buf = c.buf[:0]
	var h uint64
	for {
		b, err := c.r.ReadByte()
		if err == io.EOF {
			if len(c.buf) == 0 {
				return nil, io.EOF
			}
			return c.buf, nil
		}
		if err != nil {
			return nil, err
		}
		c.buf = append(c.buf, b)
		h = h<<1 + gear[b]
		if n := len(c.buf); n >= maxPiece || n >= minPiece && h&cutMask == 0 {
			return c.buf, nil
		}
	}
}
