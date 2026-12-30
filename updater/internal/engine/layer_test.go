package engine

import "testing"

// TestLayerLayout checks the new slot's place on the disks of the VM runs: on a whole
// MiB, exactly as big as the layer needs, within the old data partition, and with room
// before it for the shrunk file system, behind a lock's 16 MiB header too.
func TestLayerLayout(t *testing.T) {
	for _, sectors := range []uint64{66058207, 66058240, 66060288, 125827039} {
		fs := (sectors - 32768) * 512 / 4096 * 4096
		c := layerChange{DataStart: 17827840, DataSectors: sectors, Room: 6 << 30}
		c.KeepBytes = (fs-c.Room)/convertAlign*convertAlign - convertAlign
		newData, start, size := c.layout()
		switch {
		case start%2048 != 0:
			t.Errorf("%d: the slot starts at %d, not on a MiB", sectors, start)
		case size*512 != c.Room:
			t.Errorf("%d: the slot is %d sectors", sectors, size)
		case start+size > c.DataStart+c.DataSectors:
			t.Errorf("%d: the slot ends past the data partition", sectors)
		case c.DataStart+newData != start:
			t.Errorf("%d: the data partition does not end where the slot starts", sectors)
		case c.KeepBytes+16<<20 > newData*512:
			t.Errorf("%d: the file system does not fit in the data partition", sectors)
		}
	}
}
