package fsmodel

import (
	"fmt"
	"io"
	"os"
)

// Files and Dirs are the names Gen uses: a name is only ever a file's or
// only ever a directory's, so no operation meets the wrong kind.
var (
	Files = []string{"a", "b", "d/x", "d/y", "e/x"}
	Dirs  = []string{"d", "e"}
)

// Gen makes random operations for one client: on the handles it opened
// and on Shared ones (opened by someone else, used by several clients).
// Every write's data is its own, so a read tells which writes it saw.
type Gen struct {
	IntN   func(n int) int // the random source
	Client string          // names this client's handles and data
	Shared []string

	own    []string
	opened int
	wrote  int
}

var flags = []int{
	os.O_RDONLY, os.O_RDWR, os.O_WRONLY,
	os.O_RDWR | os.O_CREATE, os.O_WRONLY | os.O_CREATE, os.O_RDWR | os.O_CREATE | os.O_EXCL,
	os.O_RDWR | os.O_CREATE | os.O_TRUNC, os.O_WRONLY | os.O_TRUNC,
	os.O_WRONLY | os.O_APPEND, os.O_RDWR | os.O_APPEND | os.O_CREATE, os.O_WRONLY | os.O_APPEND | os.O_CREATE,
}

func pick[T any](g *Gen, xs []T) T { return xs[g.IntN(len(xs))] }

// Next is the client's next operation.
func (g *Gen) Next() In {
	handles := append(append([]string(nil), g.Shared...), g.own...)
	data := func() string {
		g.wrote++
		return fmt.Sprintf("%s%d.", g.Client, g.wrote)[:1+g.IntN(3)]
	}
	k := g.IntN(100)
	if len(handles) == 0 && k < 62 {
		k = 62
	}
	switch {
	case k < 22:
		return In{Kind: Write, H: pick(g, handles), Data: data() + data()}
	case k < 28:
		return In{Kind: WriteAt, H: pick(g, handles), Off: int64(g.IntN(10)), Data: data()}
	case k < 40:
		return In{Kind: Read, H: pick(g, handles), N: 1 + g.IntN(6)}
	case k < 45:
		return In{Kind: ReadAt, H: pick(g, handles), Off: int64(g.IntN(10)), N: 1 + g.IntN(6)}
	case k < 51:
		return In{Kind: Seek, H: pick(g, handles), Off: int64(g.IntN(9) - 3), Whence: pick(g, []int{io.SeekStart, io.SeekStart, io.SeekCurrent, io.SeekEnd})}
	case k < 55:
		return In{Kind: Truncate, H: pick(g, handles), Off: int64(g.IntN(8))}
	case k < 57:
		return In{Kind: Sync, H: pick(g, handles)}
	case k < 59:
		return In{Kind: Fstat, H: pick(g, handles)}
	case k < 62:
		if len(g.own) > 0 && g.IntN(4) > 0 {
			return In{Kind: Close, H: pick(g, g.own)}
		}
		return In{Kind: Close, H: pick(g, handles)}
	case k < 76:
		g.opened++
		return In{Kind: Open, H: fmt.Sprintf("%s.h%d", g.Client, g.opened), Path: pick(g, Files), Flag: pick(g, flags)}
	case k < 80:
		return In{Kind: Stat, Path: pick(g, append(append([]string(nil), Files...), Dirs...))}
	case k < 83:
		return In{Kind: Mkdir, Path: pick(g, Dirs)}
	case k < 88:
		return In{Kind: Remove, Path: pick(g, append(append([]string(nil), Files...), Dirs...))}
	case k < 93:
		if g.IntN(5) == 0 {
			return In{Kind: Rename, Path: pick(g, Dirs), Path2: pick(g, Dirs)}
		}
		return In{Kind: Rename, Path: pick(g, Files), Path2: pick(g, Files)}
	case k < 97:
		return In{Kind: Link, Path: pick(g, Files), Path2: pick(g, Files)}
	}
	return In{Kind: ReadDir, Path: pick(g, []string{"", "d", "e"})}
}

// Did tells the generator what its operation returned (an Open that
// worked gives it a handle).
func (g *Gen) Did(in In, out Out) {
	if in.Kind == Open && out.Err == "" {
		g.own = append(g.own, in.H)
	}
}

// Own are the handles the client opened.
func (g *Gen) Own() []string { return append([]string(nil), g.own...) }
