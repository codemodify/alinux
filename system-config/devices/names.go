package devices

import (
	"bufio"
	"os"
	"strings"
	"sync"
)

// idLists finds names in hwdata's pci.ids and usb.ids: a vendor's line starts with its
// ID, its products' lines with a tab and theirs.
type idLists struct {
	root Root
	mu   sync.Mutex
	read map[string]map[string]string // file → "vendor" or "vendor product" → name
}

func (r Root) idLists() *idLists { return &idLists{root: r, read: map[string]map[string]string{}} }

// lookup gives the vendor's and the product's names, reading the file once.
func (l *idLists) lookup(file, vendor, product string) (string, string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	names, ok := l.read[file]
	if !ok {
		names = readIDs(l.root.path("usr/share/hwdata/" + file))
		l.read[file] = names
	}
	return names[vendor], names[vendor+" "+product]
}

func (l *idLists) pci(vendor, product string) (string, string) {
	return l.lookup("pci.ids", vendor, product)
}

func (l *idLists) usb(vendor, product string) (string, string) {
	return l.lookup("usb.ids", vendor, product)
}

func readIDs(path string) map[string]string {
	out := map[string]string{}
	f, err := os.Open(path)
	if err != nil {
		return out
	}
	defer f.Close()
	vendor := ""
	s := bufio.NewScanner(f)
	for s.Scan() {
		line := s.Text()
		if line == "" || line[0] == '#' {
			continue
		}
		if line[0] != '\t' {
			// Lists other than devices follow the vendors ("C 00  Unclassified"): the end.
			if len(line) > 1 && line[1] == ' ' {
				break
			}
			id, name, ok := strings.Cut(line, "  ")
			if !ok {
				continue
			}
			vendor = strings.ToLower(id)
			out[vendor] = shortMaker(strings.TrimSpace(name))
			continue
		}
		if strings.HasPrefix(line, "\t\t") || vendor == "" {
			continue // subsystems
		}
		id, name, ok := strings.Cut(line[1:], "  ")
		if ok {
			out[vendor+" "+strings.ToLower(id)] = strings.TrimSpace(name)
		}
	}
	return out
}

// shortMaker leaves out what a maker's name says of its company.
func shortMaker(s string) string {
	for _, end := range []string{" Corporation", ", Inc.", " Co., Ltd.", " Inc.", " Corp."} {
		s = strings.TrimSuffix(s, end)
	}
	return s
}
