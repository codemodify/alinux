//go:build linux && (amd64 || arm64)

// Package evacuate empties the end of a mounted ext4 file system online, so that a shrink
// moves neither data nor inodes. Data: each regular file's blocks past the new end are moved, with ext4's
// own atomic move (EXT4_IOC_MOVE_EXT, as e4defrag uses), into a donor file whose
// blocks lie before it. A donor that comes out past the end, and every donor after a
// move (it then holds the old blocks), is kept under .evacuate/hold, so that nothing
// new is put there; they are deleted just before the shrink, with the file system
// unmounted. Inodes: each file, link, device and folder whose inode lies in a block
// group past the end gets a new inode before it, by a copy renamed over it (folders: a
// new folder, each entry renamed into it, renamed over the old one). Each step is a
// rename, so a power cut leaves every name whole; the next run finishes the rest. A
// folder's times are kept in .evacuate/times while it is changed, and put back by the
// next run after a power cut. It refuses, changing nothing, a size the data does not
// fit in. system-convert uses it to make room for a
// layer's system copies at the end of an alinux root.
package evacuate

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"unsafe"
)

const (
	fsIocFiemap   = 0xC020660B
	ext4MoveExt   = 0xC028660F
	extentLast    = 0x1
	extentInline  = 0x200
	extentUnknown = 0x2
	maxTries      = 1024
)

type extent struct{ logical, physical, length uint64 }

type geometry struct {
	blockSize, blocks                              uint64
	firstDataBlock, blocksPerGroup, inodesPerGroup uint64
}

// Options says what to empty: the file system on Dev, mounted at Mount, emptied past
// Keep bytes. Dry only counts what is past that end. Offline also moves what running
// programs hold: nothing else may use the file system then.
type Options struct {
	Dev, Mount   string
	Keep         uint64
	Dry, Offline bool
	Log          io.Writer
}

// Result counts what is still past the end after a run: inodes, folders with blocks
// there, and files with data there. All three are 0 when a shrink has nothing to move.
type Result struct {
	Inodes, Folders, Files int
}

// Empty says nothing is left past the end.
func (r Result) Empty() bool { return r.Inodes == 0 && r.Folders == 0 && r.Files == 0 }

type failure struct{ error }

// Run empties the end of the file system, or with Dry only counts what is there. It
// refuses, changing nothing, a size the data does not fit in with 2% to work in.
func Run(o Options) (res Result, err error) {
	defer func() {
		if r := recover(); r != nil {
			f, ok := r.(failure)
			if !ok {
				panic(r)
			}
			err = f.error
		}
	}()
	if o.Log == nil {
		o.Log = io.Discard
	}
	logw = o.Log
	g, err := readGeometry(o.Dev)
	check(err)
	keep := o.Keep
	end := keep / g.blockSize // the first block past the new end
	if end >= g.blocks {
		fail("the size is not smaller than the file system")
	}
	s := &state{mnt: filepath.Clean(o.Mount), dev: o.Dev, g: g, end: end, offline: o.Offline, dry: o.Dry}
	// What is used must fit before the end, with room to work: refused before anything
	// is changed.
	var sf syscall.Statfs_t
	check(syscall.Statfs(o.Mount, &sf))
	used := (sf.Blocks - sf.Bfree) * uint64(sf.Bsize) / g.blockSize
	used -= min(used, ownBlocks(filepath.Join(o.Mount, ".evacuate"), g.blockSize)) // a run before kept them
	if room := end - end/50; used > room {
		fail(fmt.Sprintf("%d MiB used does not fit in %d MiB with 2%% to work in: free some first, or keep it larger",
			used*g.blockSize>>20, room*g.blockSize>>20))
	}
	s.evac = filepath.Join(s.mnt, ".evacuate")
	s.hold = filepath.Join(s.evac, "hold")
	s.rootDev = devOf(s.mnt)
	// Groups wholly before the new end keep their inodes; the inodes of the rest,
	// a part group at the end too, are moved.
	s.inoLimit = (end - g.firstDataBlock) / g.blocksPerGroup * g.inodesPerGroup
	fmt.Fprintf(logw, "blocks %d of %d bytes; the new end is block %d; inodes past %d move\n", g.blocks, g.blockSize, end, s.inoLimit)
	if !s.dry {
		check(os.MkdirAll(s.hold, 0o700))
		timesDir = filepath.Join(s.evac, "times")
		check(os.MkdirAll(timesDir, 0o700))
	}
	if !s.dry {
		s.fence()
	}
	s.dataPass()
	if s.dry {
		return s.count(), nil
	}
	s.findBusy()
	for pass := 1; pass <= 8; pass++ {
		s.links = map[uint64][]string{}
		s.fence() // blocks freed past the end since: taken again
		changed := s.finishJournals()
		if s.walk(s.mnt) {
			changed = true
		}
		if s.relinkAll() {
			changed = true
		}
		fmt.Fprintf(logw, "inode pass %d: folders %d, files %d, others %d, linked %d, skipped %d, placeholders %d\n", pass, s.nDirs, s.nFiles, s.nOthers, s.nLinked, s.nSkipped, s.nParked)
		if !changed {
			break
		}
	}
	s.dataPass() // what the inode passes made: checked again
	return s.count(), nil
}

// logw is where a run says what it does.
var logw io.Writer = io.Discard

type state struct {
	mnt, evac, hold string
	dev             string
	rootDev         uint64
	g               geometry
	end, inoLimit   uint64
	offline, dry    bool
	busy            map[uint64]bool     // inodes a program has open, or as its folder
	links           map[uint64][]string // files in the tail with more names than one, by inode
	holds, parks    int
	misses          int // new inodes or blocks that came past the end
	fenced          bool

	nDirs, nFiles, nOthers, nLinked, nSkipped, nParked int
}

func (s *state) inTail(ino uint64) bool { return ino > s.inoLimit }

// fence takes every free block past the end and keeps it under .evacuate/fence, so
// that nothing new is put there while the rest runs: no data, no folder's block, and
// no inode either, since ext4 gives a new inode only in a group that has free blocks
// too. The folders under fence/ are spread over the groups as top folders are (the
// T flag); a file in one fills from its own group on, and gives back what it got
// before the end.
func (s *state) fence() {
	dir := filepath.Join(s.evac, "fence")
	check(os.MkdirAll(dir, 0o700))
	if err := setFlags(dir, fsTopdirFl); err != nil {
		fmt.Fprintln(logw, "fence: the T flag:", err)
	}
	// ext4 puts a large reservation where the last large one ended, not near its
	// file's inode; with every reservation counted small, it goes near the inode.
	if restore, err := tune(s.dev, "mb_stream_req", "1000000000"); err != nil {
		fmt.Fprintln(logw, "fence: mb_stream_req:", err)
	} else {
		defer restore()
	}
	var taken uint64
	idle, n := 0, 0
	for ; idle < 16; n++ {
		d := filepath.Join(dir, strconv.Itoa(n))
		if err := os.Mkdir(d, 0o700); err != nil {
			if errors.Is(err, fs.ErrExist) {
				continue // a run before made it
			}
			fmt.Fprintln(logw, "fence:", err)
			break
		}
		got, err := s.fill(filepath.Join(d, "f"))
		if err != nil {
			fmt.Fprintln(logw, "fence:", err)
			break
		}
		if got == 0 {
			idle++
		} else {
			idle, taken = 0, taken+got
		}
	}
	if !s.fenced || taken > 0 {
		fmt.Fprintf(logw, "fence: %d bytes past the end taken, in %d files\n", taken, n)
	}
	s.fenced = true
}

// tune sets one of the ext4 file system's settings in /sys/fs/ext4/<device>/ and
// returns a function that puts it back.
func tune(dev, name, value string) (func(), error) {
	real, err := filepath.EvalSymlinks(dev)
	if err != nil {
		return nil, err
	}
	path := filepath.Join("/sys/fs/ext4", filepath.Base(real), name)
	old, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(path, []byte(value), 0); err != nil {
		return nil, err
	}
	return func() { os.WriteFile(path, old, 0) }, nil
}

// fill reserves blocks for a new file, a piece at a time, until a piece reaches
// before the end; what it got before the end is given back.
func (s *state) fill(path string) (uint64, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	const piece = 256 << 20
	var got uint64
	for off := uint64(0); ; off += piece {
		if err := syscall.Fallocate(int(f.Fd()), 0, int64(off), piece); err != nil {
			if errors.Is(err, syscall.ENOSPC) {
				break
			}
			return got, err
		}
		exts, err := extents(path)
		if err != nil {
			return got, err
		}
		var before uint64
		for _, e := range within(exts, off, piece) {
			before += e.length - min(e.length, pastLength(e, s.end*s.g.blockSize))
		}
		got += piece - min(before, piece)
		if before > 0 {
			break
		}
	}
	return got, trim(f, s.end, s.g.blockSize)
}

// pastLength is how much of an extent lies at or past the byte limit.
func pastLength(e extent, limit uint64) uint64 {
	switch {
	case e.physical >= limit:
		return e.length
	case e.physical+e.length <= limit:
		return 0
	}
	return e.physical + e.length - limit
}

const (
	fsIocGetflags = 0x80086601
	fsIocSetflags = 0x40086602
	fsTopdirFl    = 0x00020000
)

func setFlags(path string, flag uint32) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	var flags uint32
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), fsIocGetflags, uintptr(unsafe.Pointer(&flags))); e != 0 {
		return e
	}
	flags |= flag
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), fsIocSetflags, uintptr(unsafe.Pointer(&flags))); e != 0 {
		return e
	}
	return nil
}

// dataPass moves each regular file's blocks past the end into blocks before it.
func (s *state) dataPass() {
	var files, moved, skipped int
	if have, err := os.ReadDir(s.hold); err == nil {
		s.holds = max(s.holds, len(have)) // a run before left these: their names go on from them
	}
	first := s.holds
	var bytes uint64
	err := filepath.WalkDir(s.mnt, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if path == s.evac || (path != s.mnt && devOf(path) != s.rootDev) {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		exts, err := extents(path)
		if err != nil {
			fmt.Fprintln(logw, "skip (extents):", path, err)
			skipped++
			return nil
		}
		past := pastEnd(exts, s.end, s.g.blockSize)
		if len(past) == 0 {
			return nil
		}
		files++
		if s.dry {
			for _, e := range past {
				bytes += e.length
			}
			return nil
		}
		n, h, err := move(path, past, s.end, s.g.blockSize, s.hold, &s.holds)
		s.holds += h
		if errors.Is(err, syscall.ETXTBSY) {
			// A running program's file can not be written: a copy before the end
			// takes its name, the program goes on with the old one until it ends.
			n, h, err = replace(path, s.end, s.g.blockSize, s.hold, &s.holds)
			s.holds += h
		}
		if err != nil {
			fmt.Fprintln(logw, "skip (move):", path, err)
			skipped++
			return nil
		}
		moved++
		bytes += n
		return nil
	})
	check(err)
	fmt.Fprintf(logw, "files past the end %d, moved %d, skipped %d, bytes %d, holds %d\n", files, moved, skipped, bytes, s.holds-first)
}

// findBusy notes the inodes that programs have open or use as their folder: online,
// these are left for the run from the install medium, so that no write is lost and no
// program finds its folder gone.
func (s *state) findBusy() {
	s.busy = map[uint64]bool{}
	if s.offline {
		return
	}
	pids, _ := os.ReadDir("/proc")
	for _, p := range pids {
		if _, err := strconv.Atoi(p.Name()); err != nil {
			continue
		}
		base := filepath.Join("/proc", p.Name())
		paths := []string{filepath.Join(base, "cwd"), filepath.Join(base, "root")}
		if fds, err := os.ReadDir(filepath.Join(base, "fd")); err == nil {
			for _, fd := range fds {
				paths = append(paths, filepath.Join(base, "fd", fd.Name()))
			}
		}
		for _, path := range paths {
			var st syscall.Stat_t
			if syscall.Stat(path, &st) == nil && st.Dev == s.rootDev {
				s.busy[st.Ino] = true
			}
		}
	}
	// A folder or file mounted elsewhere too (blinux's /home is its data partition's
	// home/) keeps its inode: one made anew would leave that mount on the deleted one.
	for _, mountpoint := range mountpoints() {
		var st syscall.Stat_t
		if syscall.Stat(mountpoint, &st) == nil && st.Dev == s.rootDev {
			s.busy[st.Ino] = true
		}
	}
}

// mountpoints are where this process sees a file system mounted.
func mountpoints() []string {
	data, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return nil
	}
	var points []string
	for _, line := range strings.Split(string(data), "\n") {
		if f := strings.Fields(line); len(f) > 4 {
			points = append(points, unescapeMount(f[4]))
		}
	}
	return points
}

// unescapeMount undoes mountinfo's octal escapes, such as \040 for a space.
func unescapeMount(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) {
			if n, err := strconv.ParseUint(s[i+1:i+4], 8, 8); err == nil {
				b.WriteByte(byte(n))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func (s *state) skip(why, path string, err error) {
	fmt.Fprintf(logw, "skip (%s): %s %v\n", why, path, err)
	s.nSkipped++
}

// walk moves what lies in the tail under dir, a folder before what it holds.
func (s *state) walk(dir string) (changed bool) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		s.skip("read folder", dir, err)
		return false
	}
	putTimesBack(dir)
	// A folder's move that a power cut stopped is finished first, and the copies it
	// left before they took their names are removed, the folder's times kept.
	again := false
	for _, e := range ents {
		name := e.Name()
		if strings.HasSuffix(name, ".evacuate-copy") || strings.HasSuffix(name, ".evacuate-link") {
			restore := keepTimes(dir)
			os.Remove(filepath.Join(dir, name))
			restore()
			again = true
			continue
		}
		if strings.HasPrefix(name, ".evacuate-dir-") {
			orig := filepath.Join(dir, strings.TrimPrefix(name, ".evacuate-dir-"))
			if err := s.finishDir(orig, filepath.Join(dir, name)); err != nil {
				s.skip("finish folder", orig, err)
			}
			again, changed = true, true
		}
	}
	if again {
		if ents, err = os.ReadDir(dir); err != nil {
			return changed
		}
	}
	for _, e := range ents {
		name := e.Name()
		p := filepath.Join(dir, name)
		if p == s.evac {
			continue
		}
		var st syscall.Stat_t
		if syscall.Lstat(p, &st) != nil || st.Dev != s.rootDev {
			continue // gone, or another file system mounted here
		}
		switch st.Mode & syscall.S_IFMT {
		case syscall.S_IFDIR:
			if s.inTail(st.Ino) || s.blocksInTail(p) {
				if s.busy[st.Ino] {
					s.skip("folder in use", p, nil)
				} else if err := s.rebuildDir(p); err != nil {
					s.skip("folder", p, err)
				} else {
					s.nDirs++
					changed = true
				}
			}
			if s.walk(p) {
				changed = true
			}
			continue
		case syscall.S_IFREG:
			if !s.inTail(st.Ino) {
				continue
			}
			if st.Nlink > 1 {
				s.links[st.Ino] = append(s.links[st.Ino], p)
				continue
			}
			if s.busy[st.Ino] {
				s.skip("file open", p, nil)
				continue
			}
		case syscall.S_IFSOCK:
			if !s.inTail(st.Ino) {
				continue
			}
			if !s.offline {
				s.skip("socket", p, nil)
				continue
			}
		default:
			if !s.inTail(st.Ino) {
				continue
			}
		}
		if err := s.recreate(p, &st); err != nil {
			s.skip("recreate", p, err)
			continue
		}
		if st.Mode&syscall.S_IFMT == syscall.S_IFREG {
			s.nFiles++
		} else {
			s.nOthers++
		}
		changed = true
	}
	return changed
}

func (s *state) blocksInTail(path string) bool {
	exts, err := extents(path)
	return err == nil && len(pastEnd(exts, s.end, s.g.blockSize)) > 0
}

// recreate puts a new inode, before the end, in the place of a file, link, device or
// pipe with one name: same contents, owner, permissions, attributes and times.
func (s *state) recreate(p string, st *syscall.Stat_t) error {
	tmp := p + ".evacuate-copy"
	defer keepTimes(filepath.Dir(p))()
	for try := 0; try < maxTries; try++ {
		var err error
		switch st.Mode & syscall.S_IFMT {
		case syscall.S_IFREG:
			var ok bool
			if ok, err = s.claim(tmp); err == nil && !ok {
				continue
			}
			if err == nil {
				err = copyInto(p, tmp)
			}
		case syscall.S_IFLNK:
			var target string
			if target, err = os.Readlink(p); err == nil {
				err = os.Symlink(target, tmp)
			}
		default:
			err = syscall.Mknod(tmp, st.Mode, int(st.Rdev))
		}
		if err != nil {
			os.Remove(tmp)
			return err
		}
		if ok, err := s.placed(tmp, st.Mode&syscall.S_IFMT == syscall.S_IFREG); err != nil {
			os.Remove(tmp)
			return err
		} else if !ok {
			continue
		}
		if err := attrs(p, tmp, st); err != nil {
			os.Remove(tmp)
			return err
		}
		return os.Rename(tmp, p)
	}
	return errors.New("no inode before the end")
}

// placed says whether a new inode lies before the end, with its blocks if data is
// asked about. One that does not is kept as a placeholder, so that the next is not put
// there.
func (s *state) placed(path string, data bool) (bool, error) {
	var st syscall.Stat_t
	if err := syscall.Lstat(path, &st); err != nil {
		return false, err
	}
	inode := s.inTail(st.Ino)
	blocks := data && s.blocksInTail(path)
	if !inode && !blocks {
		return true, nil
	}
	// ext4 puts a new inode in a group with free blocks; blocks freed past the end
	// since the fence (a folder rebuilt, a file replaced) make such groups again.
	if s.misses++; s.misses%8 == 0 {
		defer s.fence()
	}
	if st.Mode&syscall.S_IFMT == syscall.S_IFREG {
		f, err := os.OpenFile(path, os.O_RDWR, 0)
		if err != nil {
			return false, err
		}
		if blocks {
			err = trim(f, s.end, s.g.blockSize) // its blocks past the end are kept
		} else {
			err = f.Truncate(0) // only the inode is kept
		}
		f.Close()
		if err != nil {
			return false, err
		}
	}
	return false, s.park(path)
}

// once returns f, made safe to call twice.
func once(f func()) func() {
	done := false
	return func() {
		if !done {
			done = true
			f()
		}
	}
}

// timesDir keeps a folder's times while it is changed: in an empty file named after
// the folder's inode, as that file's own times, so that keeping them costs no sync and
// a power cut leaves them for the next run, which puts them back (walk).
var timesDir string

// keepTimes saves a folder's times; the function it returns puts them back, after an
// entry was made, renamed or removed in it.
func keepTimes(dir string) func() {
	var st syscall.Stat_t
	if syscall.Lstat(dir, &st) != nil {
		return func() {}
	}
	rec := ""
	if timesDir != "" {
		rec = filepath.Join(timesDir, strconv.FormatUint(st.Ino, 10))
		var rst syscall.Stat_t
		if syscall.Lstat(rec, &rst) == nil {
			st.Atim, st.Mtim = rst.Atim, rst.Mtim // kept by a run a power cut stopped
		} else if f, err := os.OpenFile(rec, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600); err == nil {
			f.Close()
			utimes(rec, &st)
		} else {
			rec = ""
		}
	}
	return func() {
		utimes(dir, &st)
		if rec != "" {
			os.Remove(rec)
		}
	}
}

// keptTimes puts into st the times kept for its folder, if any were.
func keptTimes(st *syscall.Stat_t) {
	var rst syscall.Stat_t
	if timesDir != "" && syscall.Lstat(filepath.Join(timesDir, strconv.FormatUint(st.Ino, 10)), &rst) == nil {
		st.Atim, st.Mtim = rst.Atim, rst.Mtim
	}
}

// putTimesBack gives a folder the times a power cut left kept for it.
func putTimesBack(dir string) {
	var st, rst syscall.Stat_t
	if timesDir == "" || syscall.Lstat(dir, &st) != nil {
		return
	}
	rec := filepath.Join(timesDir, strconv.FormatUint(st.Ino, 10))
	if syscall.Lstat(rec, &rst) == nil {
		st.Atim, st.Mtim = rst.Atim, rst.Mtim
		if utimes(dir, &st) == nil {
			os.Remove(rec)
		}
	}
}

// ownBlocks is how many blocks the files under dir hold.
func ownBlocks(dir string, blockSize uint64) uint64 {
	var n uint64
	filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		var st syscall.Stat_t
		if err == nil && syscall.Lstat(path, &st) == nil {
			n += uint64(st.Blocks) * 512 / blockSize
		}
		return nil
	})
	return n
}

// park keeps a placeholder under .evacuate/hold, deleted with the file system unmounted.
func (s *state) park(path string) error {
	for {
		name := filepath.Join(s.hold, "park-"+strconv.Itoa(s.parks))
		s.parks++
		err := renameNoReplace(path, name)
		if errors.Is(err, syscall.EEXIST) {
			continue
		}
		if err == nil {
			s.nParked++
		}
		return err
	}
}

// rebuildDir moves a folder whose inode or blocks lie past the end into a new one:
// a sibling folder is made, each entry renamed into it (each rename is atomic, so a
// power cut leaves every entry in one of the two, and the next run finishes the move),
// then the new folder renamed over the emptied old one.
func (s *state) rebuildDir(p string) error {
	ents, err := os.ReadDir(p)
	if err != nil {
		return err
	}
	for _, e := range ents {
		if devOf(filepath.Join(p, e.Name())) != s.rootDev {
			return errors.New("a file system is mounted in it")
		}
	}
	dir, name := filepath.Split(p)
	defer keepTimes(filepath.Clean(dir))()
	tmp := filepath.Join(dir, ".evacuate-dir-"+name)
	// Its own times too: moving the entries out changes them, and a power cut in the
	// middle leaves the next run to finish with what was kept here.
	restoreSelf := keepTimes(p)
	for try := 0; ; try++ {
		if try == maxTries {
			return errors.New("no folder before the end")
		}
		if err := os.Mkdir(tmp, 0o700); err != nil {
			return err
		}
		ok, err := s.placed(tmp, true)
		if err != nil {
			os.Remove(tmp)
			return err
		}
		if ok {
			break
		}
	}
	if err := s.finishDir(p, tmp); err != nil {
		return err
	}
	restoreSelf() // on the new folder, now under the name
	return nil
}

func (s *state) finishDir(orig, tmp string) error {
	var st syscall.Stat_t
	if err := syscall.Lstat(orig, &st); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return syscall.Rename(tmp, orig)
		}
		return err
	}
	keptTimes(&st) // from before the first entry was moved out
	for try := 0; ; try++ {
		ents, err := os.ReadDir(orig)
		if err != nil {
			return err
		}
		for _, e := range ents {
			if err := renameNoReplace(filepath.Join(orig, e.Name()), filepath.Join(tmp, e.Name())); err != nil {
				return err
			}
		}
		if err := attrs(orig, tmp, &st); err != nil {
			return err
		}
		err = syscall.Rename(tmp, orig) // os.Rename refuses a folder over a folder
		if err == nil {
			break
		}
		if !(errors.Is(err, syscall.ENOTEMPTY) || errors.Is(err, syscall.EEXIST)) || try == 8 {
			return err
		}
		// something was made in the old folder meanwhile: moved too
	}
	return nil
}

// relinkAll recreates the files in the tail with several names, once every name is
// known.
func (s *state) relinkAll() (changed bool) {
	for ino, names := range s.links {
		var st syscall.Stat_t
		if err := syscall.Lstat(names[0], &st); err != nil {
			continue
		}
		if int(st.Nlink) != len(names) {
			s.skip("names elsewhere", names[0], fmt.Errorf("%d of %d names found", len(names), st.Nlink))
			continue
		}
		if s.busy[ino] {
			s.skip("file open", names[0], nil)
			continue
		}
		if err := s.relink(names, &st); err != nil {
			s.skip("relink", names[0], err)
			continue
		}
		s.nLinked++
		changed = true
	}
	return changed
}

// relink makes a copy before the end and gives it every name. The names are written to
// .evacuate/link-INODE with the copy, before the first is changed, so that the next run
// gives the copy the names a power cut left.
func (s *state) relink(names []string, st *syscall.Stat_t) error {
	j := filepath.Join(s.evac, "link-"+strconv.FormatUint(st.Ino, 10))
	os.RemoveAll(j)
	if err := os.Mkdir(j, 0o700); err != nil {
		return err
	}
	tmp := names[0] + ".evacuate-copy"
	restore := once(keepTimes(filepath.Dir(names[0])))
	defer restore() // when it gives up too: the parked tries changed the folder
	for try := 0; ; try++ {
		if try == maxTries {
			return errors.New("no inode before the end")
		}
		if ok, err := s.claim(tmp); err != nil {
			return err
		} else if !ok {
			continue
		}
		if err := copyInto(names[0], tmp); err != nil {
			os.Remove(tmp)
			return err
		}
		ok, err := s.placed(tmp, true)
		if err != nil {
			os.Remove(tmp)
			return err
		}
		if ok {
			break
		}
	}
	if err := attrs(names[0], tmp, st); err != nil {
		os.Remove(tmp)
		return err
	}
	err := os.Link(tmp, filepath.Join(j, "new"))
	os.Remove(tmp)
	restore()
	if err != nil {
		return err
	}
	if err := writeSynced(filepath.Join(j, "names.tmp"), []byte(strings.Join(names, "\x00"))); err != nil {
		return err
	}
	if err := os.Rename(filepath.Join(j, "names.tmp"), filepath.Join(j, "names")); err != nil {
		return err
	}
	if err := syncPath(j); err != nil {
		return err
	}
	return finishLinks(j)
}

// finishJournals finishes what a power cut left of relinking.
func (s *state) finishJournals() (changed bool) {
	ents, _ := os.ReadDir(s.evac)
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), "link-") {
			if err := finishLinks(filepath.Join(s.evac, e.Name())); err != nil {
				s.skip("finish relink", e.Name(), err)
			}
			changed = true
		}
	}
	return changed
}

func finishLinks(j string) error {
	data, err := os.ReadFile(filepath.Join(j, "names"))
	if err != nil {
		return os.RemoveAll(j) // stopped before a name was changed: the old file stands
	}
	newPath := filepath.Join(j, "new")
	var nst syscall.Stat_t
	if err := syscall.Lstat(newPath, &nst); err != nil {
		return err
	}
	for _, name := range strings.Split(string(data), "\x00") {
		var st syscall.Stat_t
		if syscall.Lstat(name, &st) == nil && st.Ino == nst.Ino {
			continue
		}
		tmp := name + ".evacuate-link"
		restore := keepTimes(filepath.Dir(name))
		os.Remove(tmp)
		if err := os.Link(newPath, tmp); err != nil {
			return err
		}
		err := os.Rename(tmp, name)
		restore()
		if err != nil {
			return err
		}
	}
	return os.RemoveAll(j)
}

// count says what is still past the end, kept placeholders aside.
func (s *state) count() Result {
	var inodes, dirBlocks, files int
	byType := map[string]int{}
	filepath.WalkDir(s.mnt, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if path == s.evac {
			return filepath.SkipDir
		}
		var st syscall.Stat_t
		if syscall.Lstat(path, &st) != nil {
			return nil
		}
		if st.Dev != s.rootDev {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if s.inTail(st.Ino) {
			inodes++
			byType[d.Type().String()]++
			if inodes <= 5 {
				fmt.Fprintln(logw, "  still past the end:", path, st.Ino)
			}
		}
		if d.Type().IsRegular() && s.blocksInTail(path) {
			files++
		}
		if d.IsDir() && s.blocksInTail(path) {
			dirBlocks++
			if dirBlocks <= 5 {
				fmt.Fprintln(logw, "  folder with blocks past the end:", path, st.Ino)
			}
		}
		return nil
	})
	fmt.Fprintf(logw, "inodes past the end %d %v, folders with blocks past the end %d, files with data past the end %d\n", inodes, byType, dirBlocks, files)
	return Result{Inodes: inodes, Folders: dirBlocks, Files: files}
}

// move moves the file's ranges past the end into donors before it.
func move(path string, past []extent, end, blockSize uint64, hold string, holds *int) (uint64, int, error) {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return 0, 0, err
	}
	defer f.Close()
	var total uint64
	kept := 0
	for _, e := range past {
		start, length := e.logical/blockSize, e.length/blockSize
		for try := 0; ; try++ {
			if try == maxTries {
				return total, kept, errors.New("no donor before the end")
			}
			// After a power cut some names may be gone and others kept: the next
			// free one is taken.
			var name string
			var d *os.File
			for {
				name = filepath.Join(hold, strconv.Itoa(*holds+kept))
				d, err = os.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
				if !errors.Is(err, fs.ErrExist) {
					break
				}
				*holds++
			}
			if err != nil {
				return total, kept, err
			}
			kept++
			// A small donor goes near the file's own inode, which can be past the end
			// again and again: after a few tries, a large one, which ext4 puts where
			// big runs of free space are, and the file's blocks go to its start.
			donorStart := start
			donorLength := length
			if try >= 8 {
				donorStart, donorLength = 0, max(length, (32<<20)/blockSize)
			}
			if err := syscall.Fallocate(int(d.Fd()), 0, int64(donorStart*blockSize), int64(donorLength*blockSize)); err != nil {
				d.Close()
				return total, kept, fmt.Errorf("fallocate: %w", err)
			}
			de, err := extents(name)
			if err != nil {
				d.Close()
				return total, kept, err
			}
			if len(pastEnd(within(de, donorStart*blockSize, length*blockSize), end, blockSize)) > 0 {
				err := trim(d, end, blockSize) // past the end too: kept there, so the next donor is not put there
				d.Close()
				if err != nil {
					return total, kept, err
				}
				continue
			}
			var arg [40]byte
			binary.LittleEndian.PutUint32(arg[4:], uint32(d.Fd()))
			binary.LittleEndian.PutUint64(arg[8:], start)
			binary.LittleEndian.PutUint64(arg[16:], donorStart)
			binary.LittleEndian.PutUint64(arg[24:], length)
			_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), ext4MoveExt, uintptr(unsafe.Pointer(&arg[0])))
			// It now holds the old blocks, past the end: kept, and what it has before
			// the end (a large donor's rest) given back.
			terr := trim(d, end, blockSize)
			d.Close()
			if errno != 0 {
				return total, kept, fmt.Errorf("move: %w", errno)
			}
			if terr != nil {
				return total, kept, terr
			}
			if got := binary.LittleEndian.Uint64(arg[32:]); got != length {
				return total, kept, fmt.Errorf("moved %d of %d blocks", got, length)
			}
			total += length * blockSize
			break
		}
	}
	return total, kept, nil
}

// replace puts a copy of the file, whose blocks lie before the end, in its place:
// owner, permissions, times and extended attributes kept. A file with more names than
// one is left: its other names would keep the old blocks.
func replace(path string, end, blockSize uint64, hold string, holds *int) (uint64, int, error) {
	var st syscall.Stat_t
	if err := syscall.Lstat(path, &st); err != nil {
		return 0, 0, err
	}
	if st.Nlink > 1 {
		return 0, 0, errors.New("a running program's file with more than one name")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, 0, err
	}
	kept := 0
	defer keepTimes(filepath.Dir(path))()
	for try := 0; try < maxTries; try++ {
		tmp := path + ".evacuate-copy"
		f, err := os.OpenFile(tmp, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return 0, kept, err
		}
		_, err = f.Write(data)
		if err == nil {
			err = f.Sync()
		}
		f.Close()
		if err != nil {
			os.Remove(tmp)
			return 0, kept, err
		}
		exts, err := extents(tmp)
		if err != nil {
			os.Remove(tmp)
			return 0, kept, err
		}
		if len(pastEnd(exts, end, blockSize)) > 0 {
			// kept, so that the next copy is not put there
			if err := os.Rename(tmp, filepath.Join(hold, "copy-"+strconv.Itoa(*holds+kept))); err != nil {
				return 0, kept, err
			}
			kept++
			continue
		}
		if err := attrs(path, tmp, &st); err != nil {
			os.Remove(tmp)
			return 0, kept, err
		}
		if err := os.Rename(tmp, path); err != nil {
			os.Remove(tmp)
			return 0, kept, err
		}
		return uint64(len(data)), kept, nil
	}
	return 0, kept, errors.New("no copy before the end")
}

// attrs gives to the owner, extended attributes, permissions and times of from, in
// that order: a change of owner clears capabilities and set-id bits.
func attrs(from, to string, st *syscall.Stat_t) error {
	if err := os.Lchown(to, int(st.Uid), int(st.Gid)); err != nil {
		return err
	}
	names := make([]byte, 64<<10)
	n, err := xattrCall(syscall.SYS_LLISTXATTR, from, "", names)
	if err != nil && !errors.Is(err, syscall.ENOTSUP) {
		return err
	}
	for _, name := range strings.Split(string(names[:max(n, 0)]), "\x00") {
		if name == "" {
			continue
		}
		value := make([]byte, 64<<10)
		m, err := xattrCall(syscall.SYS_LGETXATTR, from, name, value)
		if err != nil {
			return err
		}
		if _, err := xattrCall(syscall.SYS_LSETXATTR, to, name, value[:m]); err != nil {
			return err
		}
	}
	if st.Mode&syscall.S_IFMT != syscall.S_IFLNK {
		if err := syscall.Chmod(to, st.Mode&0o7777); err != nil {
			return err
		}
	}
	return utimes(to, st)
}

func xattrCall(trap uintptr, path, name string, buf []byte) (int, error) {
	p, err := syscall.BytePtrFromString(path)
	if err != nil {
		return 0, err
	}
	var bp unsafe.Pointer
	if len(buf) > 0 {
		bp = unsafe.Pointer(&buf[0])
	}
	var r uintptr
	var errno syscall.Errno
	if trap == syscall.SYS_LLISTXATTR {
		r, _, errno = syscall.Syscall(trap, uintptr(unsafe.Pointer(p)), uintptr(bp), uintptr(len(buf)))
	} else {
		np, err := syscall.BytePtrFromString(name)
		if err != nil {
			return 0, err
		}
		if trap == syscall.SYS_LSETXATTR {
			_, _, errno = syscall.Syscall6(trap, uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(np)), uintptr(bp), uintptr(len(buf)), 0, 0)
		} else {
			r, _, errno = syscall.Syscall6(trap, uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(np)), uintptr(bp), uintptr(len(buf)), 0, 0)
		}
	}
	if errno != 0 {
		return 0, errno
	}
	return int(r), nil
}

// utimes sets access and change times, not following a link.
func utimes(path string, st *syscall.Stat_t) error {
	p, err := syscall.BytePtrFromString(path)
	if err != nil {
		return err
	}
	ts := [2]syscall.Timespec{st.Atim, st.Mtim}
	fdcwd, nofollow := -100, 0x100
	_, _, errno := syscall.Syscall6(syscall.SYS_UTIMENSAT, uintptr(fdcwd), uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&ts[0])), uintptr(nofollow), 0, 0)
	if errno != 0 {
		return errno
	}
	return nil
}

func renameNoReplace(from, to string) error {
	f, err := syscall.BytePtrFromString(from)
	if err != nil {
		return err
	}
	t, err := syscall.BytePtrFromString(to)
	if err != nil {
		return err
	}
	fdcwd := -100
	_, _, errno := syscall.Syscall6(sysRenameat2, uintptr(fdcwd), uintptr(unsafe.Pointer(f)), uintptr(fdcwd), uintptr(unsafe.Pointer(t)), 1, 0)
	if errno != 0 {
		return errno
	}
	return nil
}

// claim makes an empty file and says whether its inode lies before the end; one that
// does not is parked. Asking before the data is copied keeps a miss cheap.
func (s *state) claim(path string) (bool, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return false, err
	}
	f.Close()
	ok, err := s.placed(path, false)
	if err != nil {
		os.Remove(path)
	}
	return ok, err
}

// copyInto copies a file's data into an empty file made before, its holes kept, and
// syncs it.
func copyInto(from, to string) error {
	src, err := os.Open(from)
	if err != nil {
		return err
	}
	defer src.Close()
	info, err := src.Stat()
	if err != nil {
		return err
	}
	dst, err := os.OpenFile(to, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	defer dst.Close()
	buf := make([]byte, 1<<20)
	size := info.Size()
	for off := int64(0); off < size; {
		data, err := syscall.Seek(int(src.Fd()), off, 3) // SEEK_DATA
		if errors.Is(err, syscall.ENXIO) {
			break
		}
		if err != nil {
			return err
		}
		hole, err := syscall.Seek(int(src.Fd()), data, 4) // SEEK_HOLE
		if err != nil {
			return err
		}
		for at := data; at < hole; {
			n, err := src.ReadAt(buf[:min(int64(len(buf)), hole-at)], at)
			if n > 0 {
				if _, werr := dst.WriteAt(buf[:n], at); werr != nil {
					return werr
				}
				at += int64(n)
			}
			if err != nil {
				if errors.Is(err, io.EOF) {
					break
				}
				return err
			}
		}
		off = hole
	}
	if err := dst.Truncate(size); err != nil {
		return err
	}
	return dst.Sync()
}

func writeSynced(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

func syncPath(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

// trim gives back a hold's blocks before the end, so that holds keep only blocks past it.
func trim(f *os.File, end, blockSize uint64) error {
	exts, err := extents(f.Name())
	if err != nil {
		return err
	}
	const punch = 0x02 | 0x01 // FALLOC_FL_PUNCH_HOLE | FALLOC_FL_KEEP_SIZE
	limit := end * blockSize
	for _, e := range exts {
		if e.physical >= limit {
			continue
		}
		length := min(e.length, limit-e.physical)
		if err := syscall.Fallocate(int(f.Fd()), punch, int64(e.logical), int64(length)); err != nil {
			return fmt.Errorf("giving back a hold's blocks: %w", err)
		}
	}
	return nil
}

// within are the parts of exts in the file's bytes [from, from+length).
func within(exts []extent, from, length uint64) []extent {
	var out []extent
	for _, e := range exts {
		lo, hi := max(e.logical, from), min(e.logical+e.length, from+length)
		if lo < hi {
			out = append(out, extent{lo, e.physical + lo - e.logical, hi - lo})
		}
	}
	return out
}

// pastEnd are the parts of exts whose blocks lie at or past block end, by file offset.
func pastEnd(exts []extent, end, blockSize uint64) []extent {
	var out []extent
	limit := end * blockSize
	for _, e := range exts {
		if e.physical+e.length <= limit {
			continue
		}
		if e.physical >= limit {
			out = append(out, e)
			continue
		}
		cut := limit - e.physical
		out = append(out, extent{e.logical + cut, limit, e.length - cut})
	}
	return out
}

func extents(path string) ([]extent, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []extent
	var start uint64
	const count = 256
	buf := make([]byte, 32+56*count)
	for {
		clear(buf)
		binary.LittleEndian.PutUint64(buf[0:], start)
		binary.LittleEndian.PutUint64(buf[8:], ^uint64(0)-start)
		binary.LittleEndian.PutUint32(buf[16:], 1) // FIEMAP_FLAG_SYNC
		binary.LittleEndian.PutUint32(buf[24:], count)
		_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), fsIocFiemap, uintptr(unsafe.Pointer(&buf[0])))
		if errno != 0 {
			return nil, errno
		}
		n := binary.LittleEndian.Uint32(buf[20:])
		if n == 0 {
			return out, nil
		}
		last := false
		for i := range n {
			e := buf[32+56*i:]
			flags := binary.LittleEndian.Uint32(e[40:])
			x := extent{binary.LittleEndian.Uint64(e[0:]), binary.LittleEndian.Uint64(e[8:]), binary.LittleEndian.Uint64(e[16:])}
			if flags&(extentInline|extentUnknown) == 0 {
				out = append(out, x)
			}
			start = x.logical + x.length
			if flags&extentLast != 0 {
				last = true
			}
		}
		if last {
			return out, nil
		}
	}
}

func readGeometry(dev string) (geometry, error) {
	f, err := os.Open(dev)
	if err != nil {
		return geometry{}, err
	}
	defer f.Close()
	sb := make([]byte, 1024)
	if _, err := f.ReadAt(sb, 1024); err != nil {
		return geometry{}, err
	}
	if binary.LittleEndian.Uint16(sb[0x38:]) != 0xEF53 {
		return geometry{}, errors.New("not ext4")
	}
	blocks := uint64(binary.LittleEndian.Uint32(sb[0x4:]))
	if binary.LittleEndian.Uint32(sb[0x60:])&0x80 != 0 { // 64bit
		blocks |= uint64(binary.LittleEndian.Uint32(sb[0x150:])) << 32
	}
	return geometry{
		blockSize:      1024 << binary.LittleEndian.Uint32(sb[0x18:]),
		blocks:         blocks,
		firstDataBlock: uint64(binary.LittleEndian.Uint32(sb[0x14:])),
		blocksPerGroup: uint64(binary.LittleEndian.Uint32(sb[0x20:])),
		inodesPerGroup: uint64(binary.LittleEndian.Uint32(sb[0x28:])),
	}, nil
}

func devOf(path string) uint64 {
	var st syscall.Stat_t
	if syscall.Lstat(path, &st) != nil {
		return 0
	}
	return st.Dev
}

func check(err error) {
	if err != nil {
		panic(failure{err})
	}
}

func fail(msg string) { panic(failure{errors.New(msg)}) }
