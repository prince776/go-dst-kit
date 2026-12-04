// Package fsmodel is a sequential reference model of a POSIX file system,
// small enough to read in one sitting, for validating the kit's simulated
// disk (device/simdisk). It is written from POSIX and the os package's
// documentation, not from simdisk's code, and is itself checked against
// the operating system (this package's tests run random operation
// sequences on a real directory and require the model to predict every
// result).
//
// It models what one process sees with no crash: names, hard links,
// directories, open handles with their offsets and flags, and the result
// and error kind of every operation. It has no durability: what a crash
// may leave is simdisk's crash model's subject, not this one's.
//
// Three things use it: Model (for check.Linearizable: a concurrent
// history against the simulated disk must be equivalent to some order of
// its operations here), Run (performs an operation on a dst.FS and
// reports what happened, in the model's terms), and Gen (random
// operations).
//
// Only tests import it.
//
// Verified:
//   - [model-covers-the-surface] Every method of dst.FS and dst.File,
//     and every function of package dst that takes one, is exercised by
//     an operation of the model or listed with why it isn't.
//   - [model-is-the-os] Every operation's result and error kind, and the
//     tree left behind, are what the os package gives on a real
//     directory, on Linux and on macOS.
package fsmodel

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest/check"
)

// Kind is an operation's kind.
type Kind string

const (
	Open     Kind = "open"     // H, Path, Flag
	Write    Kind = "write"    // H, Data
	WriteAt  Kind = "writeat"  // H, Off, Data
	Read     Kind = "read"     // H, N
	ReadAt   Kind = "readat"   // H, Off, N
	Seek     Kind = "seek"     // H, Off, Whence
	Truncate Kind = "truncate" // H, Off (the size)
	Sync     Kind = "sync"     // H
	Close    Kind = "close"    // H
	Fstat    Kind = "fstat"    // H
	Stat     Kind = "stat"     // Path
	Mkdir    Kind = "mkdir"    // Path
	Remove   Kind = "remove"   // Path
	Rename   Kind = "rename"   // Path, Path2
	Link     Kind = "link"     // Path, Path2
	ReadDir  Kind = "readdir"  // Path

	MkdirAll     Kind = "mkdirall"     // Path
	RemoveAll    Kind = "removeall"    // Path
	TruncateName Kind = "truncatename" // Path, Off (the size)
	Chmod        Kind = "chmod"        // Path, N (the mode): files only (see step)
	FileChmod    Kind = "fchmod"       // H, N
	Fdatasync    Kind = "fdatasync"    // H
	Preallocate  Kind = "preallocate"  // H, Off, N
	MmapRead     Kind = "mmap"         // H
	Lock         Kind = "lock"         // H (the lock's name), Path
	Unlock       Kind = "unlock"       // H

	Create     Kind = "create"     // H, Path: dst.Create
	OpenRead   Kind = "openread"   // H, Path: dst.Open
	WriteFile  Kind = "writefile"  // Path, Data: dst.WriteFile
	SyncDir    Kind = "syncdir"    // Path: dst.SyncDir
	Name       Kind = "name"       // H: File.Name
	HReadDir   Kind = "hreaddir"   // H, N (0: File.ReadDir, 1: dst.Readdir, 2: dst.Readdirnames): the whole directory, once per handle
	Chtimes    Kind = "chtimes"    // Path, Off (the time, in seconds): dst.Chtimes, then the time Stat shows
	FreeSpace  Kind = "freespace"  // dst.FreeSpace: whether it can tell
	MkdirTemp  Kind = "mkdirtemp"  // Path (the directory), Path2: dst.MkdirTemp, then the new directory renamed to Path2 (removed if that fails)
	CreateTemp Kind = "createtemp" // Path, Path2: dst.CreateTemp, likewise
	DirFSRead  Kind = "dirfsread"  // Path (the root), Path2: fs.ReadFile of dst.DirFS
	Glob       Kind = "glob"       // Path (the pattern): dst.Glob
	Walk       Kind = "walk"       // Path (the root), N (0: dst.Walk, 1: dst.WalkDir): the names visited, in order
)

// Kinds are every kind of operation.
var Kinds = []Kind{Open, Write, WriteAt, Read, ReadAt, Seek, Truncate, Sync, Close, Fstat, Stat, Mkdir, Remove, Rename, Link, ReadDir,
	MkdirAll, RemoveAll, TruncateName, Chmod, FileChmod, Fdatasync, Preallocate, MmapRead, Lock, Unlock,
	Create, OpenRead, WriteFile, SyncDir, Name, HReadDir, Chtimes, FreeSpace, MkdirTemp, CreateTemp, DirFSRead, Glob, Walk}

// Platform is whose answer the model gives where Linux and macOS differ.
// Each difference is a field of quirks, below, with what differs.
type Platform string

const (
	Linux  Platform = "linux"
	Darwin Platform = "darwin"
)

// In is one operation. H names a handle: Open makes it (a name the caller
// chooses, never used before), the handle operations use it.
type In struct {
	Kind        Kind
	H           string
	Path, Path2 string
	Flag        int // Open's: os.O_RDONLY/O_WRONLY/O_RDWR, with O_CREATE, O_EXCL, O_TRUNC, O_APPEND
	Off         int64
	N           int
	Whence      int
	Data        string
}

// Out is what an operation returned: the error's kind ("" for none), and
// what the kind of operation reports.
type Out struct {
	Err  string // "", ENOENT, EEXIST, ENOTEMPTY, ENOTDIR, EISDIR, EBADF, EINVAL, EPERM, EACCES, EIO, ENOSPC, EOF, closed, locked, is-dir, append-writeat, or "other: ..."
	N    int    // Write, WriteAt: bytes written; Stat, Fstat: a file's permission bits
	Data string // Read, ReadAt, MmapRead: the bytes; ReadDir: the names, sorted, comma-separated
	Off  int64  // Seek: the new offset; Stat, Fstat: the size (-1 for a directory); Open: -1 for a directory
}

func (in In) String() string {
	switch in.Kind {
	case Open:
		return fmt.Sprintf("open %s as %s (%s)", in.Path, in.H, flagString(in.Flag))
	case Write:
		return fmt.Sprintf("write %q to %s", in.Data, in.H)
	case WriteAt:
		return fmt.Sprintf("writeat %q at %d to %s", in.Data, in.Off, in.H)
	case Read:
		return fmt.Sprintf("read %d from %s", in.N, in.H)
	case ReadAt:
		return fmt.Sprintf("readat %d at %d from %s", in.N, in.Off, in.H)
	case Seek:
		return fmt.Sprintf("seek %s to %d (whence %d)", in.H, in.Off, in.Whence)
	case Truncate:
		return fmt.Sprintf("truncate %s to %d", in.H, in.Off)
	case Rename, Link:
		return fmt.Sprintf("%s %s %s", in.Kind, in.Path, in.Path2)
	case Create, OpenRead:
		return fmt.Sprintf("%s %s as %s", in.Kind, in.Path, in.H)
	case WriteFile:
		return fmt.Sprintf("writefile %s %q", in.Path, in.Data)
	case HReadDir:
		return fmt.Sprintf("list %s (%s)", in.H, []string{"File.ReadDir", "Readdir", "Readdirnames"}[in.N])
	case Chtimes:
		return fmt.Sprintf("chtimes %s %d", in.Path, in.Off)
	case MkdirTemp, CreateTemp, DirFSRead:
		return fmt.Sprintf("%s %s %s", in.Kind, in.Path, in.Path2)
	case Walk:
		return fmt.Sprintf("%s %s", []string{"walk", "walkdir"}[in.N], in.Path)
	case FreeSpace:
		return "freespace"
	case Sync, Close, Fstat, Fdatasync, MmapRead, Unlock, Name:
		return fmt.Sprintf("%s %s", in.Kind, in.H)
	case TruncateName:
		return fmt.Sprintf("truncate the name %s to %d", in.Path, in.Off)
	case Chmod:
		return fmt.Sprintf("chmod %s %o", in.Path, in.N)
	case FileChmod:
		return fmt.Sprintf("fchmod %s %o", in.H, in.N)
	case Preallocate:
		return fmt.Sprintf("preallocate %d at %d of %s", in.N, in.Off, in.H)
	case Lock:
		return fmt.Sprintf("lock %s as %s", in.Path, in.H)
	}
	return fmt.Sprintf("%s %s", in.Kind, in.Path)
}

func (o Out) String() string {
	var parts []string
	if o.Err != "" {
		parts = append(parts, o.Err)
	}
	if o.N != 0 {
		parts = append(parts, "n="+strconv.Itoa(o.N))
	}
	if o.Data != "" {
		parts = append(parts, strconv.Quote(o.Data))
	}
	if o.Off != 0 {
		parts = append(parts, "off/size="+strconv.FormatInt(o.Off, 10))
	}
	if len(parts) == 0 {
		return "ok"
	}
	return strings.Join(parts, " ")
}

func flagString(flag int) string {
	s := []string{"O_RDONLY", "O_WRONLY", "O_RDWR"}[flag&3]
	for _, f := range []struct {
		bit  int
		name string
	}{{os.O_CREATE, "O_CREATE"}, {os.O_EXCL, "O_EXCL"}, {os.O_TRUNC, "O_TRUNC"}, {os.O_APPEND, "O_APPEND"}} {
		if flag&f.bit != 0 {
			s += "|" + f.name
		}
	}
	return s
}

// The model's state, and its text form (the checker compares states, so
// the form is canonical: sorted, inodes numbered in name order).

type inode struct {
	dir  bool
	data string
	mode int // a file's permission bits
}

type handle struct {
	ino    *inode
	off    int64
	flag   int
	closed bool
	path   string // as opened: File.Name
}

type state struct {
	names   map[string]*inode // "a", "d", "d/x": the root is implicit
	handles map[string]*handle
	locks   map[string]*inode // held locks, by the name Lock gave them
	os      Platform
}

func newState(os Platform) *state {
	return &state{names: map[string]*inode{}, handles: map[string]*handle{}, locks: map[string]*inode{}, os: os}
}

func (s *state) encode() string {
	var b strings.Builder
	ids := map[*inode]int{}
	id := func(x *inode) int {
		if _, ok := ids[x]; !ok {
			ids[x] = len(ids)
			if x.dir {
				fmt.Fprintf(&b, "i%d dir\n", ids[x])
			} else {
				fmt.Fprintf(&b, "i%d %o %q\n", ids[x], x.mode, x.data)
			}
		}
		return ids[x]
	}
	names := make([]string, 0, len(s.names))
	for n := range s.names {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		fmt.Fprintf(&b, "n %s i%d\n", n, id(s.names[n]))
	}
	hs := make([]string, 0, len(s.handles))
	for h := range s.handles {
		hs = append(hs, h)
	}
	sort.Strings(hs)
	for _, h := range hs {
		x := s.handles[h]
		if x.closed {
			fmt.Fprintf(&b, "h %s closed %d %s\n", h, x.flag, x.path)
		} else {
			fmt.Fprintf(&b, "h %s i%d %d %d %s\n", h, id(x.ino), x.off, x.flag, x.path)
		}
	}
	ls := make([]string, 0, len(s.locks))
	for l := range s.locks {
		ls = append(ls, l)
	}
	sort.Strings(ls)
	for _, l := range ls {
		fmt.Fprintf(&b, "l %s i%d\n", l, id(s.locks[l]))
	}
	return b.String()
}

func decode(text string, os Platform) *state {
	s := newState(os)
	inodes := map[string]*inode{}
	for _, line := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		if line == "" {
			continue
		}
		f := strings.SplitN(line, " ", 3)
		switch {
		case f[0] == "n":
			name, ino, _ := strings.Cut(line[2:], " ")
			s.names[name] = inodes[ino]
		case f[0] == "l":
			name, ino, _ := strings.Cut(line[2:], " ")
			s.locks[name] = inodes[ino]
		case f[0] == "h":
			g := strings.Fields(line)
			if g[2] == "closed" {
				flag, _ := strconv.Atoi(g[3])
				s.handles[g[1]] = &handle{closed: true, flag: flag, path: g[4]}
				continue
			}
			off, _ := strconv.ParseInt(g[3], 10, 64)
			flag, _ := strconv.Atoi(g[4])
			s.handles[g[1]] = &handle{ino: inodes[g[2]], off: off, flag: flag, path: g[5]}
		case f[1] == "dir":
			inodes[f[0]] = &inode{dir: true}
		default:
			mode, _ := strconv.ParseInt(f[1], 8, 32)
			data, _ := strconv.Unquote(f[2])
			inodes[f[0]] = &inode{data: data, mode: int(mode)}
		}
	}
	return s
}

func parent(path string) string {
	if i := strings.LastIndexByte(path, '/'); i >= 0 {
		return path[:i]
	}
	return ""
}

// parentErr is why path's directory can't hold a name: "" (it can),
// ENOENT (it, or one above it, doesn't exist) or ENOTDIR (one is a file).
func (s *state) parentErr(path string) string {
	p := parent(path)
	if p == "" {
		return ""
	}
	if e := s.parentErr(p); e != "" {
		return e
	}
	switch x := s.names[p]; {
	case x == nil:
		return "ENOENT"
	case !x.dir:
		return "ENOTDIR"
	}
	return ""
}

// lookup is the file or directory at path, or why there is none.
func (s *state) lookup(path string) (*inode, string) {
	if e := s.parentErr(path); e != "" {
		return nil, e
	}
	if x := s.names[path]; x != nil {
		return x, ""
	}
	return nil, "ENOENT"
}

func writeAt(data string, off int64, p string) string {
	for int64(len(data)) < off {
		data += "\x00"
	}
	end := off + int64(len(p))
	if end >= int64(len(data)) {
		return data[:off] + p
	}
	return data[:off] + p + data[end:]
}

func resize(data string, size int64) string {
	if size < int64(len(data)) {
		return data[:size]
	}
	return writeAt(data, size, "")
}

// step applies in to s and returns what the os package returns.
func (s *state) step(in In) Out {
	var h *handle
	switch in.Kind {
	case Create:
		return s.step(In{Kind: Open, H: in.H, Path: in.Path, Flag: os.O_RDWR | os.O_CREATE | os.O_TRUNC})
	case OpenRead:
		return s.step(In{Kind: Open, H: in.H, Path: in.Path, Flag: os.O_RDONLY})
	case WriteFile:
		const tmp = "\x00writefile"
		if out := s.step(In{Kind: Open, H: tmp, Path: in.Path, Flag: os.O_WRONLY | os.O_CREATE | os.O_TRUNC}); out.Err != "" {
			return out
		}
		s.step(In{Kind: Write, H: tmp, Data: in.Data})
		delete(s.handles, tmp)
		return Out{}
	case Name:
		if h := s.handles[in.H]; h != nil {
			return Out{Data: h.path} // also once closed
		}
		return Out{Err: "other: no such handle " + in.H}
	case Write, WriteAt, Read, ReadAt, Seek, Truncate, Sync, Close, Fstat, FileChmod, Fdatasync, Preallocate, MmapRead, HReadDir:
		h = s.handles[in.H]
		if h == nil {
			return Out{Err: "other: no such handle " + in.H}
		}
		if in.Kind == WriteAt && h.flag&os.O_APPEND != 0 {
			return Out{Err: "append-writeat"} // the os package refuses it, before it looks at the file
		}
		if in.Kind == Preallocate && s.os == Darwin {
			return Out{} // dst.Preallocate does nothing there, whatever the handle
		}
		if (in.Kind == Preallocate || in.Kind == Fdatasync) && h.closed && s.os == Linux {
			return Out{Err: "EBADF"} // the system call on the closed descriptor, not the os package's check
		}
		if h.closed {
			return Out{Err: "closed"}
		}
	}
	readable := func() bool { return h.flag&3 != os.O_WRONLY }
	writable := func() bool { return h.flag&3 != os.O_RDONLY }
	switch in.Kind {
	case Open:
		if e := s.parentErr(in.Path); e != "" {
			return Out{Err: e}
		}
		x := s.names[in.Path]
		switch {
		case x != nil && in.Flag&os.O_CREATE != 0 && in.Flag&os.O_EXCL != 0:
			return Out{Err: "EEXIST"}
		case x != nil && x.dir:
			if in.Flag&3 != os.O_RDONLY || in.Flag&(os.O_TRUNC|os.O_CREATE) != 0 {
				return Out{Err: "EISDIR"}
			}
			s.handles[in.H] = &handle{ino: x, flag: in.Flag, path: in.Path}
			return Out{Off: -1}
		case x == nil && in.Flag&os.O_CREATE == 0:
			return Out{Err: "ENOENT"}
		case x == nil:
			x = &inode{mode: 0o644}
			s.names[in.Path] = x
		case in.Flag&os.O_TRUNC != 0:
			x.data = ""
		}
		s.handles[in.H] = &handle{ino: x, flag: in.Flag, path: in.Path}
		return Out{}
	case Write:
		if !writable() {
			return Out{Err: "EBADF"}
		}
		off := h.off
		if h.flag&os.O_APPEND != 0 {
			off = int64(len(h.ino.data))
		}
		h.ino.data = writeAt(h.ino.data, off, in.Data)
		h.off = off + int64(len(in.Data))
		return Out{N: len(in.Data)}
	case WriteAt:
		if !writable() {
			return Out{Err: "EBADF"}
		}
		h.ino.data = writeAt(h.ino.data, in.Off, in.Data)
		return Out{N: len(in.Data)}
	case Read, ReadAt:
		if !readable() {
			return Out{Err: "EBADF"}
		}
		if h.ino.dir {
			return Out{Err: "EISDIR"}
		}
		off := h.off
		if in.Kind == ReadAt {
			off = in.Off
		}
		got := ""
		if off < int64(len(h.ino.data)) {
			got = h.ino.data[off:min(off+int64(in.N), int64(len(h.ino.data)))]
		}
		out := Out{Data: got}
		if in.Kind == Read {
			h.off += int64(len(got))
			if got == "" {
				out.Err = "EOF"
			}
		} else if len(got) < in.N {
			out.Err = "EOF" // io.ReaderAt: a short read says why
		}
		return out
	case Seek:
		base := int64(0)
		switch in.Whence {
		case io.SeekCurrent:
			base = h.off
		case io.SeekEnd:
			base = int64(len(h.ino.data))
		}
		if base+in.Off < 0 {
			return Out{Err: "EINVAL"}
		}
		h.off = base + in.Off
		return Out{Off: h.off}
	case Truncate:
		if !writable() {
			return Out{Err: "EINVAL"}
		}
		h.ino.data = resize(h.ino.data, in.Off)
		return Out{}
	case Sync, Fdatasync:
		return Out{}
	case Close:
		*h = handle{closed: true, flag: h.flag & os.O_APPEND, path: h.path}
		return Out{}
	case Fstat:
		if h.ino.dir {
			return Out{Off: -1}
		}
		return Out{Off: int64(len(h.ino.data)), N: h.ino.mode}
	case FileChmod:
		if h.ino.dir {
			return Out{Err: "is-dir"}
		}
		h.ino.mode = in.N
		return Out{}
	case Preallocate:
		if !writable() {
			return Out{Err: "EBADF"}
		}
		return Out{}
	case MmapRead:
		if !readable() && h.ino.data != "" { // an empty file maps to nothing, with no mmap call
			return Out{Err: "EACCES"}
		}
		return Out{Data: h.ino.data}
	case Stat:
		x, e := s.lookup(in.Path)
		switch {
		case e != "":
			return Out{Err: e}
		case x.dir:
			return Out{Off: -1}
		}
		return Out{Off: int64(len(x.data)), N: x.mode}
	case Mkdir:
		if e := s.parentErr(in.Path); e != "" {
			return Out{Err: e}
		}
		if s.names[in.Path] != nil {
			return Out{Err: "EEXIST"}
		}
		s.names[in.Path] = &inode{dir: true}
		return Out{}
	case MkdirAll:
		parts := strings.Split(in.Path, "/")
		for i := range parts {
			p := strings.Join(parts[:i+1], "/")
			switch x := s.names[p]; {
			case x == nil:
				s.names[p] = &inode{dir: true}
			case !x.dir:
				return Out{Err: "ENOTDIR"}
			}
		}
		return Out{}
	case Remove:
		x, e := s.lookup(in.Path)
		if e != "" {
			return Out{Err: e}
		}
		if x.dir && len(s.children(in.Path)) > 0 {
			return Out{Err: "ENOTEMPTY"}
		}
		delete(s.names, in.Path)
		return Out{}
	case RemoveAll:
		if e := s.parentErr(in.Path); e != "" {
			if e == "ENOTDIR" {
				return Out{Err: e}
			}
			return Out{}
		}
		for _, c := range s.children(in.Path) {
			delete(s.names, c)
		}
		delete(s.names, in.Path)
		return Out{}
	case Rename:
		x, xerr := s.lookup(in.Path)
		perr := s.parentErr(in.Path2)
		var y *inode
		if perr == "" {
			y = s.names[in.Path2]
		}
		if y != nil && y.dir {
			// The os package's rule, not POSIX's (which replaces an empty
			// directory): os.Rename refuses an existing directory as the
			// new name, even the old name itself; a bad old name's error
			// comes first.
			if xerr != "" {
				return Out{Err: xerr}
			}
			return Out{Err: "EEXIST"}
		}
		if s.os == Linux && perr != "" && s.parentErr(in.Path) == "" {
			return Out{Err: perr} // Linux finds both directories before it looks for the old name; macOS the old name first
		}
		if xerr != "" {
			return Out{Err: xerr}
		}
		if perr != "" {
			return Out{Err: perr}
		}
		if x == y {
			return Out{} // two names of one file (or one name): POSIX does nothing
		}
		if x.dir {
			if y != nil && s.os == Darwin {
				return Out{Err: "ENOTDIR"} // macOS looks at the new name's kind first
			}
			if strings.HasPrefix(in.Path2, in.Path+"/") {
				return Out{Err: "EINVAL"} // a directory into itself
			}
			if y != nil {
				return Out{Err: "ENOTDIR"}
			}
			for _, c := range s.children(in.Path) {
				s.names[in.Path2+c[len(in.Path):]] = s.names[c]
				delete(s.names, c)
			}
		}
		s.names[in.Path2] = x
		delete(s.names, in.Path)
		return Out{}
	case Link:
		x, e := s.lookup(in.Path)
		if e != "" {
			return Out{Err: e}
		}
		if x.dir && s.os == Darwin {
			return Out{Err: "EPERM"} // macOS refuses a directory before it looks at the new name
		}
		if e := s.parentErr(in.Path2); e != "" {
			return Out{Err: e}
		}
		if s.names[in.Path2] != nil {
			return Out{Err: "EEXIST"}
		}
		if x.dir {
			return Out{Err: "EPERM"}
		}
		s.names[in.Path2] = x
		return Out{}
	case ReadDir:
		if in.Path != "" {
			x, e := s.lookup(in.Path)
			if e != "" {
				return Out{Err: e}
			}
			if !x.dir {
				return Out{Err: "ENOTDIR"}
			}
		}
		var names []string
		for n := range s.names {
			if parent(n) == in.Path {
				names = append(names, n[strings.LastIndexByte(n, '/')+1:])
			}
		}
		sort.Strings(names)
		return Out{Data: strings.Join(names, ",")}
	case TruncateName:
		x, e := s.lookup(in.Path)
		switch {
		case e != "":
			return Out{Err: e}
		case x.dir:
			return Out{Err: "EISDIR"}
		}
		x.data = resize(x.data, in.Off)
		return Out{}
	case Chmod:
		// Files only: a directory without its search bit would fail
		// everything under it, differently for root. On a directory this
		// operation does nothing and says "is-dir" (Run does the same).
		x, e := s.lookup(in.Path)
		switch {
		case e != "":
			return Out{Err: e}
		case x.dir:
			return Out{Err: "is-dir"}
		}
		x.mode = in.N
		return Out{}
	case Lock:
		if e := s.parentErr(in.Path); e != "" {
			return Out{Err: e}
		}
		x := s.names[in.Path]
		if x != nil && x.dir {
			return Out{Err: "EISDIR"}
		}
		if x == nil {
			x = &inode{mode: 0o644}
			s.names[in.Path] = x
		}
		for _, held := range s.locks {
			if held == x {
				return Out{Err: "locked"}
			}
		}
		s.locks[in.H] = x
		return Out{}
	case HReadDir:
		if !h.ino.dir {
			return Out{Err: "ENOTDIR"}
		}
		// The directory this handle is of, wherever its name is now.
		at, found := "", false
		for n, x := range s.names {
			if x == h.ino {
				at, found = n, true
			}
		}
		if !found && s.os == Linux {
			// A removed directory: Linux's getdents fails; macOS lists
			// nothing.
			return Out{Err: "ENOENT"}
		}
		var names []string
		for n := range s.names {
			if found && parent(n) == at && n != at {
				names = append(names, n[strings.LastIndexByte(n, '/')+1:])
			}
		}
		sort.Strings(names)
		return Out{Data: strings.Join(names, ",")}
	case SyncDir:
		if in.Path == "" {
			return Out{}
		}
		_, e := s.lookup(in.Path)
		return Out{Err: e} // a file's name works too: it is opened and synced
	case Chtimes:
		if in.Path == "" {
			return Out{Off: in.Off}
		}
		if _, e := s.lookup(in.Path); e != "" {
			return Out{Err: e}
		}
		return Out{Off: in.Off}
	case FreeSpace:
		return Out{}
	case MkdirTemp, CreateTemp:
		if in.Path != "" {
			x, e := s.lookup(in.Path)
			if e != "" {
				return Out{Err: e}
			}
			if !x.dir {
				return Out{Err: "ENOTDIR"}
			}
		}
		tmp := "\x00temp"
		if in.Path != "" {
			tmp = in.Path + "/" + tmp
		}
		s.names[tmp] = &inode{dir: in.Kind == MkdirTemp, mode: 0o600}
		out := s.step(In{Kind: Rename, Path: tmp, Path2: in.Path2})
		delete(s.names, tmp) // gone either way: renamed, or removed after the failure
		return out
	case DirFSRead:
		name := in.Path2
		if in.Path != "" {
			name = in.Path + "/" + in.Path2
		}
		x, e := s.lookup(name)
		switch {
		case e != "":
			return Out{Err: e}
		case x.dir:
			return Out{Err: "EISDIR"}
		}
		return Out{Data: x.data}
	case Glob:
		var names []string
		for n := range s.names {
			if ok, _ := path.Match(in.Path, n); ok {
				names = append(names, n)
			}
		}
		sort.Strings(names)
		return Out{Data: strings.Join(names, ",")}
	case Walk:
		if in.Path != "" {
			if _, e := s.lookup(in.Path); e != "" {
				return Out{Err: e}
			}
		}
		var visit func(at string) []string
		visit = func(at string) []string {
			out := []string{at}
			if at == "" {
				out = []string{"."}
			}
			var kids []string
			for n := range s.names {
				if parent(n) == at && n != at {
					kids = append(kids, n)
				}
			}
			sort.Strings(kids)
			for _, k := range kids {
				if s.names[k].dir {
					out = append(out, visit(k)...)
				} else {
					out = append(out, k)
				}
			}
			return out
		}
		return Out{Data: strings.Join(visit(in.Path), ",")}
	case Unlock:
		if s.locks[in.H] == nil {
			return Out{Err: "other: no such lock " + in.H}
		}
		delete(s.locks, in.H)
		return Out{}
	}
	return Out{Err: "other: no such operation " + string(in.Kind)}
}

// children are the names under dir.
func (s *state) children(dir string) []string {
	var out []string
	for n := range s.names {
		if strings.HasPrefix(n, dir+"/") {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out
}

// Sequential is the model run one operation at a time.
type Sequential struct{ s *state }

// NewSequential is an empty file system, as os shows it.
func NewSequential(os Platform) *Sequential { return &Sequential{newState(os)} }

// Step applies in and returns what a POSIX file system returns.
func (m *Sequential) Step(in In) Out { return m.s.step(in) }

// Tree is the file system's names and contents, one per line, sorted.
func (m *Sequential) Tree() string {
	names := make([]string, 0, len(m.s.names))
	for n := range m.s.names {
		names = append(names, n)
	}
	sort.Strings(names)
	var b strings.Builder
	for _, n := range names {
		if x := m.s.names[n]; x.dir {
			fmt.Fprintf(&b, "%s/\n", n)
		} else {
			fmt.Fprintf(&b, "%s %q\n", n, x.data)
		}
	}
	return b.String()
}

// Faults are the injected failures Model accepts: an operation that
// returned one of these error kinds must have done nothing.
type Faults struct{ Errors []string }

// Model is the file system as an object for check.Linearizable. An
// operation whose output is one of faults' errors is legal and changes
// nothing (an injected failure: [io-error-does-nothing],
// [meta-error-does-nothing]); any other output must be the model's.
func Model(os Platform, faults Faults) check.Model[string, In, Out] {
	return check.Model[string, In, Out]{
		Init: func() string { return "" },
		Step: func(st string, in In, out Out, known bool) (bool, string) {
			if known {
				for _, e := range faults.Errors {
					if out.Err == e {
						return true, st
					}
				}
			}
			s := decode(st, os)
			want := s.step(in)
			return !known || want == out, s.encode()
		},
		Describe: func(in In, out Out, known bool) string {
			if !known {
				return in.String() + " -> ?"
			}
			return in.String() + " -> " + out.String()
		},
	}
}

// ErrKind is err as an Out's Err.
func ErrKind(err error) string {
	var errno syscall.Errno
	switch {
	case err == nil:
		return ""
	case err == io.EOF:
		return "EOF"
	case errors.Is(err, os.ErrClosed), strings.Contains(err.Error(), "use of closed file"):
		return "closed" // a closed directory's listing says it in words only
	case errors.Is(err, dst.ErrLocked):
		return "locked"
	case strings.Contains(err.Error(), "invalid use of WriteAt"):
		return "append-writeat"
	case errors.As(err, &errno):
		switch errno {
		case syscall.ENOENT:
			return "ENOENT"
		case syscall.EEXIST:
			return "EEXIST"
		case syscall.ENOTEMPTY:
			return "ENOTEMPTY"
		case syscall.ENOTDIR:
			return "ENOTDIR"
		case syscall.EISDIR:
			return "EISDIR"
		case syscall.EPERM:
			return "EPERM"
		case syscall.EACCES:
			return "EACCES"
		case syscall.EBADF:
			return "EBADF"
		case syscall.EINVAL:
			return "EINVAL"
		case syscall.EIO:
			return "EIO"
		case syscall.ENOSPC:
			return "ENOSPC"
		}
	case errors.Is(err, fs.ErrNotExist):
		return "ENOENT"
	case errors.Is(err, fs.ErrExist):
		return "EEXIST"
	}
	return "other: " + err.Error()
}

// Handles are the open files and held locks of a run, by the names Open
// and Lock gave them.
type Handles struct {
	files   map[string]dst.File
	unlocks map[string]func() error
}

// NewHandles is no handles.
func NewHandles() *Handles {
	return &Handles{files: map[string]dst.File{}, unlocks: map[string]func() error{}}
}

// Close closes every file and releases every lock.
func (hs *Handles) Close() {
	for h, f := range hs.files {
		f.Close()
		delete(hs.files, h)
	}
	for h, unlock := range hs.unlocks {
		unlock()
		delete(hs.unlocks, h)
	}
}

// Run performs in on fsys and returns what happened.
func Run(fsys dst.FS, hs *Handles, in In) Out {
	var f dst.File
	switch in.Kind {
	case Write, WriteAt, Read, ReadAt, Seek, Truncate, Sync, Close, Fstat, FileChmod, Fdatasync, Preallocate, MmapRead, HReadDir, Name:
		if f = hs.files[in.H]; f == nil {
			return Out{Err: "other: no such handle " + in.H}
		}
	}
	stat := func(fi fs.FileInfo, err error) Out {
		switch {
		case err != nil:
			return Out{Err: ErrKind(err)}
		case fi.IsDir():
			return Out{Off: -1}
		}
		return Out{Off: fi.Size(), N: int(fi.Mode().Perm())}
	}
	dot := func(p string) string {
		if p == "" {
			return "."
		}
		return p
	}
	switch in.Kind {
	case Open, Create, OpenRead:
		var f dst.File
		var err error
		switch in.Kind {
		case Create:
			f, err = dst.Create(fsys, in.Path)
		case OpenRead:
			f, err = dst.Open(fsys, in.Path)
		default:
			f, err = fsys.OpenFile(in.Path, in.Flag, 0o644)
		}
		if err != nil {
			return Out{Err: ErrKind(err)}
		}
		hs.files[in.H] = f
		if fi, err := f.Stat(); err == nil && fi.IsDir() {
			return Out{Off: -1}
		}
		return Out{}
	case Write:
		n, err := f.Write([]byte(in.Data))
		return Out{N: n, Err: ErrKind(err)}
	case WriteAt:
		n, err := f.WriteAt([]byte(in.Data), in.Off)
		return Out{N: n, Err: ErrKind(err)}
	case Read:
		p := make([]byte, in.N)
		n, err := f.Read(p)
		return Out{Data: string(p[:n]), Err: ErrKind(err)}
	case ReadAt:
		p := make([]byte, in.N)
		n, err := f.ReadAt(p, in.Off)
		return Out{Data: string(p[:n]), Err: ErrKind(err)}
	case Seek:
		off, err := f.Seek(in.Off, in.Whence)
		return Out{Off: off, Err: ErrKind(err)}
	case Truncate:
		return Out{Err: ErrKind(f.Truncate(in.Off))}
	case Sync:
		return Out{Err: ErrKind(f.Sync())}
	case Fdatasync:
		return Out{Err: ErrKind(dst.Fdatasync(f))}
	case Close:
		return Out{Err: ErrKind(f.Close())}
	case Fstat:
		return stat(f.Stat())
	case FileChmod:
		if fi, err := f.Stat(); err != nil {
			return Out{Err: ErrKind(err)}
		} else if fi.IsDir() {
			return Out{Err: "is-dir"}
		}
		return Out{Err: ErrKind(dst.FileChmod(f, fs.FileMode(in.N)))}
	case Preallocate:
		return Out{Err: ErrKind(dst.Preallocate(f, in.Off, int64(in.N)))}
	case MmapRead:
		data, unmap, err := dst.MmapRead(f)
		if err != nil {
			return Out{Err: ErrKind(err)}
		}
		out := Out{Data: string(data)}
		unmap()
		return out
	case Stat:
		return stat(fsys.Stat(in.Path))
	case Mkdir:
		return Out{Err: ErrKind(fsys.Mkdir(in.Path, 0o755))}
	case MkdirAll:
		return Out{Err: ErrKind(fsys.MkdirAll(in.Path, 0o755))}
	case Remove:
		return Out{Err: ErrKind(fsys.Remove(in.Path))}
	case RemoveAll:
		return Out{Err: ErrKind(fsys.RemoveAll(in.Path))}
	case Rename:
		return Out{Err: ErrKind(fsys.Rename(in.Path, in.Path2))}
	case Link:
		return Out{Err: ErrKind(dst.Link(fsys, in.Path, in.Path2))}
	case TruncateName:
		return Out{Err: ErrKind(dst.Truncate(fsys, in.Path, in.Off))}
	case Chmod:
		if fi, err := fsys.Stat(in.Path); err != nil {
			return Out{Err: ErrKind(err)}
		} else if fi.IsDir() {
			return Out{Err: "is-dir"}
		}
		return Out{Err: ErrKind(dst.Chmod(fsys, in.Path, fs.FileMode(in.N)))}
	case WriteFile:
		return Out{Err: ErrKind(dst.WriteFile(fsys, in.Path, []byte(in.Data), 0o644))}
	case Name:
		return Out{Data: f.Name()}
	case HReadDir:
		var names []string
		var err error
		switch in.N {
		case 0:
			var es []fs.DirEntry
			es, err = f.ReadDir(-1)
			for _, e := range es {
				names = append(names, e.Name())
			}
		case 1:
			var fis []fs.FileInfo
			fis, err = dst.Readdir(f, -1)
			for _, fi := range fis {
				names = append(names, fi.Name())
			}
		default:
			names, err = dst.Readdirnames(f, -1)
		}
		if err != nil {
			return Out{Err: ErrKind(err)}
		}
		sort.Strings(names)
		return Out{Data: strings.Join(names, ",")}
	case SyncDir:
		return Out{Err: ErrKind(dst.SyncDir(fsys, dot(in.Path)))}
	case Chtimes:
		t := time.Unix(in.Off, 0)
		if err := dst.Chtimes(fsys, dot(in.Path), t, t); err != nil {
			return Out{Err: ErrKind(err)}
		}
		fi, err := fsys.Stat(dot(in.Path))
		if err != nil {
			return Out{Err: ErrKind(err)}
		}
		return Out{Off: fi.ModTime().Unix()}
	case FreeSpace:
		if _, ok := dst.FreeSpace(fsys); !ok {
			return Out{Err: "other: FreeSpace can't tell"}
		}
		return Out{}
	case MkdirTemp, CreateTemp:
		var name string
		var err error
		if in.Kind == MkdirTemp {
			name, err = dst.MkdirTemp(fsys, dot(in.Path), "t-*-x")
		} else {
			var f dst.File
			if f, err = dst.CreateTemp(fsys, dot(in.Path), "t-*-x"); err == nil {
				name = f.Name()
				f.Close()
			}
		}
		if err != nil {
			return Out{Err: ErrKind(err)}
		}
		name = filepath.ToSlash(filepath.Clean(name))
		if base := path.Base(name); !strings.HasPrefix(base, "t-") || !strings.HasSuffix(base, "-x") || len(base) < 5 || path.Dir(name) != dot(in.Path) {
			return Out{Err: "other: the temporary name " + name + " isn't t-*-x in " + dot(in.Path)}
		}
		if err := fsys.Rename(name, in.Path2); err != nil {
			fsys.RemoveAll(name)
			return Out{Err: ErrKind(err)}
		}
		return Out{}
	case DirFSRead:
		data, err := fs.ReadFile(dst.DirFS(fsys, dot(in.Path)), in.Path2)
		return Out{Data: string(data), Err: ErrKind(err)}
	case Glob:
		names, err := dst.Glob(fsys, in.Path)
		if err != nil {
			return Out{Err: ErrKind(err)}
		}
		for i := range names {
			names[i] = filepath.ToSlash(names[i])
		}
		sort.Strings(names)
		return Out{Data: strings.Join(names, ",")}
	case Walk:
		var seen []string
		var err error
		if in.N == 0 {
			err = dst.Walk(fsys, dot(in.Path), func(p string, _ fs.FileInfo, err error) error {
				seen = append(seen, filepath.ToSlash(p))
				return err
			})
		} else {
			err = dst.WalkDir(fsys, dot(in.Path), func(p string, _ fs.DirEntry, err error) error {
				seen = append(seen, filepath.ToSlash(p))
				return err
			})
		}
		if err != nil {
			return Out{Err: ErrKind(err)}
		}
		return Out{Data: strings.Join(seen, ",")}
	case Lock:
		unlock, err := dst.LockFile(fsys, in.Path)
		if err != nil {
			return Out{Err: ErrKind(err)}
		}
		hs.unlocks[in.H] = unlock
		return Out{}
	case Unlock:
		unlock := hs.unlocks[in.H]
		if unlock == nil {
			return Out{Err: "other: no such lock " + in.H}
		}
		delete(hs.unlocks, in.H)
		return Out{Err: ErrKind(unlock())}
	case ReadDir:
		path := in.Path
		if path == "" {
			path = "."
		}
		es, err := fsys.ReadDir(path)
		if err != nil {
			return Out{Err: ErrKind(err)}
		}
		names := make([]string, len(es))
		for i, e := range es {
			names[i] = e.Name()
		}
		sort.Strings(names)
		return Out{Data: strings.Join(names, ",")}
	}
	return Out{Err: "other: no such operation " + string(in.Kind)}
}
