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
	"sort"
	"strconv"
	"strings"
	"syscall"

	"github.com/prince776/go-dst-kit/check"
	"github.com/prince776/go-dst-kit/dst"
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
	Err  string // "", ENOENT, EEXIST, ENOTEMPTY, EBADF, EINVAL, EIO, ENOSPC, EOF, closed, append-writeat, or "other: ..."
	N    int    // Write, WriteAt: bytes written
	Data string // Read, ReadAt: the bytes; ReadDir: the names, sorted, comma-separated
	Off  int64  // Seek: the new offset; Stat, Fstat: the size (-1 for a directory)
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
	case Sync, Close, Fstat:
		return fmt.Sprintf("%s %s", in.Kind, in.H)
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
}

type handle struct {
	ino    *inode
	off    int64
	flag   int
	closed bool
}

type state struct {
	names   map[string]*inode // "a", "d", "d/x": the root is implicit
	handles map[string]*handle
}

func newState() *state {
	return &state{names: map[string]*inode{}, handles: map[string]*handle{}}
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
				fmt.Fprintf(&b, "i%d %q\n", ids[x], x.data)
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
			fmt.Fprintf(&b, "h %s closed %d\n", h, x.flag)
		} else {
			fmt.Fprintf(&b, "h %s i%d %d %d\n", h, id(x.ino), x.off, x.flag)
		}
	}
	return b.String()
}

func decode(text string) *state {
	s := newState()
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
		case f[0] == "h":
			g := strings.Fields(line)
			if g[2] == "closed" {
				flag, _ := strconv.Atoi(g[3])
				s.handles[g[1]] = &handle{closed: true, flag: flag}
				continue
			}
			off, _ := strconv.ParseInt(g[3], 10, 64)
			flag, _ := strconv.Atoi(g[4])
			s.handles[g[1]] = &handle{ino: inodes[g[2]], off: off, flag: flag}
		case f[1] == "dir":
			inodes[f[0]] = &inode{dir: true}
		default:
			data, _ := strconv.Unquote(line[len(f[0])+1:])
			inodes[f[0]] = &inode{data: data}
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

// hasParent reports whether path's directory exists.
func (s *state) hasParent(path string) bool {
	p := parent(path)
	return p == "" || s.names[p] != nil && s.names[p].dir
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

// step applies in to s and returns what a POSIX file system returns.
func (s *state) step(in In) Out {
	var h *handle
	switch in.Kind {
	case Write, WriteAt, Read, ReadAt, Seek, Truncate, Sync, Close, Fstat:
		h = s.handles[in.H]
		if h == nil {
			return Out{Err: "other: no such handle " + in.H}
		}
		if in.Kind == WriteAt && h.flag&os.O_APPEND != 0 {
			return Out{Err: "append-writeat"} // the os package refuses it, before it looks at the file
		}
		if h.closed {
			return Out{Err: "closed"}
		}
	}
	readable := func() bool { return h.flag&3 != os.O_WRONLY }
	writable := func() bool { return h.flag&3 != os.O_RDONLY }
	switch in.Kind {
	case Open:
		if !s.hasParent(in.Path) {
			return Out{Err: "ENOENT"}
		}
		x := s.names[in.Path]
		switch {
		case x != nil && in.Flag&os.O_CREATE != 0 && in.Flag&os.O_EXCL != 0:
			return Out{Err: "EEXIST"}
		case x == nil && in.Flag&os.O_CREATE == 0:
			return Out{Err: "ENOENT"}
		case x == nil:
			x = &inode{}
			s.names[in.Path] = x
		case in.Flag&os.O_TRUNC != 0:
			x.data = ""
		}
		s.handles[in.H] = &handle{ino: x, flag: in.Flag}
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
		if in.Off < int64(len(h.ino.data)) {
			h.ino.data = h.ino.data[:in.Off]
		} else {
			h.ino.data = writeAt(h.ino.data, in.Off, "")
		}
		return Out{}
	case Sync:
		return Out{}
	case Close:
		*h = handle{closed: true, flag: h.flag & os.O_APPEND}
		return Out{}
	case Fstat:
		return Out{Off: int64(len(h.ino.data))}
	case Stat:
		x := s.names[in.Path]
		if x == nil || !s.hasParent(in.Path) {
			return Out{Err: "ENOENT"}
		}
		if x.dir {
			return Out{Off: -1}
		}
		return Out{Off: int64(len(x.data))}
	case Mkdir:
		if !s.hasParent(in.Path) {
			return Out{Err: "ENOENT"}
		}
		if s.names[in.Path] != nil {
			return Out{Err: "EEXIST"}
		}
		s.names[in.Path] = &inode{dir: true}
		return Out{}
	case Remove:
		x := s.names[in.Path]
		if x == nil {
			return Out{Err: "ENOENT"}
		}
		if x.dir && len(s.children(in.Path)) > 0 {
			return Out{Err: "ENOTEMPTY"}
		}
		delete(s.names, in.Path)
		return Out{}
	case Rename:
		x, y := s.names[in.Path], s.names[in.Path2]
		if x != nil && y != nil && y.dir {
			// The os package's rule, not POSIX's (which replaces an empty
			// directory): os.Rename refuses an existing directory as the
			// new name, even the old name itself.
			return Out{Err: "EEXIST"}
		}
		if x == nil || !s.hasParent(in.Path2) {
			return Out{Err: "ENOENT"}
		}
		if x == y {
			return Out{} // two names of one file (or one name): POSIX does nothing
		}
		if x.dir {
			for _, c := range s.children(in.Path) {
				s.names[in.Path2+c[len(in.Path):]] = s.names[c]
				delete(s.names, c)
			}
		}
		s.names[in.Path2] = x
		delete(s.names, in.Path)
		return Out{}
	case Link:
		x := s.names[in.Path]
		if x == nil || !s.hasParent(in.Path2) {
			return Out{Err: "ENOENT"}
		}
		if s.names[in.Path2] != nil {
			return Out{Err: "EEXIST"}
		}
		s.names[in.Path2] = x
		return Out{}
	case ReadDir:
		if in.Path != "" && (s.names[in.Path] == nil || !s.names[in.Path].dir) {
			return Out{Err: "ENOENT"}
		}
		var names []string
		for n := range s.names {
			if parent(n) == in.Path {
				names = append(names, n[strings.LastIndexByte(n, '/')+1:])
			}
		}
		sort.Strings(names)
		return Out{Data: strings.Join(names, ",")}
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

// NewSequential is an empty file system.
func NewSequential() *Sequential { return &Sequential{newState()} }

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
func Model(faults Faults) check.Model[string, In, Out] {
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
			s := decode(st)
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
	case errors.Is(err, os.ErrClosed):
		return "closed"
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

// Handles are the open files of a run, by the names Open gave them.
type Handles map[string]dst.File

// Run performs in on fsys and returns what happened.
func Run(fsys dst.FS, hs Handles, in In) Out {
	var f dst.File
	switch in.Kind {
	case Write, WriteAt, Read, ReadAt, Seek, Truncate, Sync, Close, Fstat:
		if f = hs[in.H]; f == nil {
			return Out{Err: "other: no such handle " + in.H}
		}
	}
	switch in.Kind {
	case Open:
		f, err := fsys.OpenFile(in.Path, in.Flag, 0o644)
		if err == nil {
			hs[in.H] = f
		}
		return Out{Err: ErrKind(err)}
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
	case Close:
		return Out{Err: ErrKind(f.Close())}
	case Fstat:
		fi, err := f.Stat()
		if err != nil {
			return Out{Err: ErrKind(err)}
		}
		return Out{Off: fi.Size()}
	case Stat:
		fi, err := fsys.Stat(in.Path)
		switch {
		case err != nil:
			return Out{Err: ErrKind(err)}
		case fi.IsDir():
			return Out{Off: -1}
		}
		return Out{Off: fi.Size()}
	case Mkdir:
		return Out{Err: ErrKind(fsys.Mkdir(in.Path, 0o755))}
	case Remove:
		return Out{Err: ErrKind(fsys.Remove(in.Path))}
	case Rename:
		return Out{Err: ErrKind(fsys.Rename(in.Path, in.Path2))}
	case Link:
		return Out{Err: ErrKind(dst.Link(fsys, in.Path, in.Path2))}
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
