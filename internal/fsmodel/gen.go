package fsmodel

import (
	"fmt"
	"io"
	"os"
)

// Files and Dirs are the names Gen uses: most operations take a file's
// name where a file's belongs and a directory's where a directory's does;
// about one in eight takes any name, so files meet directories (and
// names under files) too.
var (
	Files = []string{"a", "b", "d/x", "d/y", "e/x"}
	Dirs  = []string{"d", "e"}
	odd   = []string{"a/x", "d/x/y", "f/g/h"} // under a file, or under nothing
)

// Flags are the Open flags Gen uses.
var Flags = []int{
	os.O_RDONLY, os.O_RDWR, os.O_WRONLY,
	os.O_RDWR | os.O_CREATE, os.O_WRONLY | os.O_CREATE, os.O_RDWR | os.O_CREATE | os.O_EXCL,
	os.O_RDWR | os.O_CREATE | os.O_TRUNC, os.O_WRONLY | os.O_TRUNC,
	os.O_WRONLY | os.O_APPEND, os.O_RDWR | os.O_APPEND | os.O_CREATE, os.O_WRONLY | os.O_APPEND | os.O_CREATE,
	os.O_RDWR | os.O_SYNC, os.O_WRONLY | os.O_CREATE | os.O_SYNC | os.O_APPEND,
}

// Gen makes random operations for one client: on the handles it opened
// and on Shared ones (opened by someone else, used by several clients).
// Every write's data is its own, so a read tells which writes it saw.
type Gen struct {
	IntN   func(n int) int // the random source
	Client string          // names this client's handles and data
	Shared []string
	// DirHandles, shared by the clients of one run, are the handles that
	// are directories': Gen gives them only what the model defines for
	// one (no Seek: a directory's offset is the platform's own business).
	DirHandles map[string]bool

	// OneStep leaves out MkdirAll, RemoveAll and the helpers made of
	// several calls (WriteFile, SyncDir, the temporary names, DirFS,
	// Glob, the walks, Chtimes with its Stat), which are several
	// operations on a real system too (for concurrent clients, where
	// only single steps have one order).
	OneStep bool

	own    []string
	locks  []string
	listed map[string]bool // directory handles this client listed
	opened int
	wrote  int
}

func pick[T any](g *Gen, xs []T) T { return xs[g.IntN(len(xs))] }

func (g *Gen) file() string {
	if g.IntN(8) == 0 {
		return g.any()
	}
	return pick(g, Files)
}

func (g *Gen) dir() string {
	if g.IntN(8) == 0 {
		return g.any()
	}
	return pick(g, Dirs)
}

func (g *Gen) any() string {
	return pick(g, append(append(append([]string(nil), Files...), Dirs...), odd...))
}

// Next is the client's next operation.
func (g *Gen) Next() In {
	handles := append(append([]string(nil), g.Shared...), g.own...)
	data := func() string {
		g.wrote++
		return fmt.Sprintf("%s%d.", g.Client, g.wrote)[:1+g.IntN(3)]
	}
	if extra := g.IntN(100); extra < 18 {
		return g.more(extra, handles)
	}
	k := g.IntN(120)
	if len(handles) == 0 && k < 70 {
		k = 70 + g.IntN(50)
	}
	var h string
	if k < 70 {
		h = pick(g, handles)
		if g.DirHandles[h] && (k >= 46 && k < 52 || k >= 64 && k < 68) {
			k = 30 // a Read, where a file's handle would Seek, Preallocate or MmapRead
		}
		if g.DirHandles[h+listedMark] && k >= 28 && k < 40 {
			// A Read of a directory handle that has been listed: where
			// the listing left the handle's offset is the file system's
			// own (ext4's end-of-directory offset makes read(2) say
			// EINVAL where it says EISDIR before), so ReadAt instead.
			k = 40
		}
	}
	switch {
	case k < 22:
		return In{Kind: Write, H: h, Data: data() + data()}
	case k < 28:
		return In{Kind: WriteAt, H: h, Off: int64(g.IntN(10)), Data: data()}
	case k < 40:
		return In{Kind: Read, H: h, N: 1 + g.IntN(6)}
	case k < 46:
		return In{Kind: ReadAt, H: h, Off: int64(g.IntN(10)), N: 1 + g.IntN(6)}
	case k < 52:
		return In{Kind: Seek, H: h, Off: int64(g.IntN(9) - 3), Whence: pick(g, []int{io.SeekStart, io.SeekStart, io.SeekCurrent, io.SeekEnd})}
	case k < 56:
		return In{Kind: Truncate, H: h, Off: int64(g.IntN(8))}
	case k < 58:
		return In{Kind: Sync, H: h}
	case k < 59:
		return In{Kind: Fdatasync, H: h}
	case k < 61:
		return In{Kind: Fstat, H: h}
	case k < 63:
		return In{Kind: FileChmod, H: h, N: pick(g, modes)}
	case k < 64:
		if len(g.own) > 0 && g.IntN(4) > 0 {
			h = pick(g, g.own)
		}
		return In{Kind: Close, H: h}
	case k < 66:
		return In{Kind: Preallocate, H: h, Off: int64(g.IntN(8)), N: 1 + g.IntN(8)}
	case k < 68:
		return In{Kind: MmapRead, H: h}
	case k < 70:
		return In{Kind: Close, H: h}
	case k < 86:
		g.opened++
		path := g.file()
		if g.IntN(10) == 0 {
			path = pick(g, Dirs)
		}
		return In{Kind: Open, H: fmt.Sprintf("%s.h%d", g.Client, g.opened), Path: path, Flag: pick(g, Flags)}
	case k < 90:
		return In{Kind: Stat, Path: g.any()}
	case k < 93:
		return In{Kind: Mkdir, Path: g.dir()}
	case k < 95 && g.OneStep:
		return In{Kind: Mkdir, Path: g.dir()}
	case k < 95:
		return In{Kind: MkdirAll, Path: pick(g, []string{"d", "e", "f/g", "d/x", "e/z/w"})}
	case k < 100:
		return In{Kind: Remove, Path: g.any()}
	case k < 101 && g.OneStep:
		return In{Kind: Remove, Path: g.any()}
	case k < 101:
		return In{Kind: RemoveAll, Path: g.any()}
	case k < 106:
		if g.IntN(5) == 0 {
			return In{Kind: Rename, Path: g.dir(), Path2: g.dir()}
		}
		return In{Kind: Rename, Path: g.file(), Path2: g.file()}
	case k < 110:
		return In{Kind: Link, Path: g.file(), Path2: g.file()}
	case k < 112:
		return In{Kind: TruncateName, Path: g.file(), Off: int64(g.IntN(8))}
	case k < 114:
		return In{Kind: Chmod, Path: g.file(), N: pick(g, modes)}
	case k < 117:
		if len(g.locks) > 0 && g.IntN(2) == 0 {
			l := pick(g, g.locks)
			return In{Kind: Unlock, H: l}
		}
		g.opened++
		return In{Kind: Lock, H: fmt.Sprintf("%s.l%d", g.Client, g.opened), Path: pick(g, []string{"a", "b", "LOCK", "d/x"})}
	}
	return In{Kind: ReadDir, Path: pick(g, []string{"", "d", "e", "a", "f"})}
}

// listedMark, after a handle's name in DirHandles, says the handle has
// been listed (shared by the clients of a run, as the handles are).
const listedMark = " listed"

// more are the helper operations: Create, Open, WriteFile, SyncDir,
// Name, a directory handle's listing, Chtimes, FreeSpace, the temporary
// names, DirFS, Glob and the walks.
func (g *Gen) more(k int, handles []string) In {
	switch {
	case k < 2:
		g.opened++
		return In{Kind: Create, H: fmt.Sprintf("%s.h%d", g.Client, g.opened), Path: g.file()}
	case k < 4:
		g.opened++
		path := g.file()
		if g.IntN(3) == 0 {
			path = pick(g, Dirs)
		}
		return In{Kind: OpenRead, H: fmt.Sprintf("%s.h%d", g.Client, g.opened), Path: path}
	case k < 6 && !g.OneStep:
		g.wrote++
		return In{Kind: WriteFile, Path: g.file(), Data: fmt.Sprintf("%s%d!", g.Client, g.wrote)}
	case k < 7 && !g.OneStep:
		return In{Kind: SyncDir, Path: pick(g, []string{"", "d", "e", "a", "f"})}
	case k < 8 && len(handles) > 0:
		return In{Kind: Name, H: pick(g, handles)}
	case k < 10:
		// Each directory handle is listed once, whole: where a second
		// listing starts after the directory changed is the platform's.
		for _, h := range g.own {
			if g.DirHandles[h] && !g.listed[h] {
				if g.listed == nil {
					g.listed = map[string]bool{}
				}
				g.listed[h] = true
				g.DirHandles[h+listedMark] = true
				return In{Kind: HReadDir, H: h, N: g.IntN(3)}
			}
		}
		g.opened++
		return In{Kind: OpenRead, H: fmt.Sprintf("%s.h%d", g.Client, g.opened), Path: pick(g, Dirs)}
	case k < 11 && !g.OneStep:
		return In{Kind: Chtimes, Path: g.any(), Off: int64(1_000_000_000 + g.IntN(1000)*3600)}
	case k < 12:
		return In{Kind: FreeSpace}
	case k < 13 && !g.OneStep:
		return In{Kind: MkdirTemp, Path: pick(g, []string{"", "", "d", "e", "a"}), Path2: pick(g, []string{"d", "e", "t1", "t2", "d/t"})}
	case k < 14 && !g.OneStep:
		return In{Kind: CreateTemp, Path: pick(g, []string{"", "d", "e", "a"}), Path2: g.file()}
	case k < 15 && !g.OneStep:
		return In{Kind: DirFSRead, Path: pick(g, []string{"", "d", "e"}), Path2: pick(g, []string{"a", "b", "x", "y", "d/x", "d"})}
	case k < 16 && !g.OneStep:
		return In{Kind: Glob, Path: pick(g, []string{"*", "?", "d/*", "*/x", "e/?", "[ab]", "z*"})}
	case k < 18 && !g.OneStep:
		return In{Kind: Walk, Path: pick(g, []string{"", "d", "e", "a", "f"}), N: g.IntN(2)}
	}
	return In{Kind: Stat, Path: g.any()}
}

// modes are the permission bits Gen sets: all leave the owner able to
// read and write, so what follows doesn't depend on who runs the test.
var modes = []int{0o600, 0o644, 0o640, 0o660}

// Did tells the generator what its operation returned (an Open that
// worked gives it a handle).
func (g *Gen) Did(in In, out Out) {
	switch {
	case (in.Kind == Open || in.Kind == Create || in.Kind == OpenRead) && out.Err == "":
		g.own = append(g.own, in.H)
		if out.Off == -1 && g.DirHandles != nil {
			g.DirHandles[in.H] = true
		}
	case in.Kind == Lock && out.Err == "":
		g.locks = append(g.locks, in.H)
	case in.Kind == Unlock:
		for i, l := range g.locks {
			if l == in.H {
				g.locks = append(g.locks[:i:i], g.locks[i+1:]...)
				break
			}
		}
	}
}

// Own are the handles the client opened.
func (g *Gen) Own() []string { return append([]string(nil), g.own...) }
