package dsttest

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/realworld"
)

// Verifies: [chdir] (a process's working directory is its own: other
// processes on the host resolve against theirs, and the host's tree is
// shared)
// Fails if: two processes of one host started in different directories
// see each other's working directory, or a file one makes by a relative
// name isn't there for the other by the tree's name.
func TestChdirProcessIsolation(t *testing.T) {
	err := escapeRun(func(h *Harness) {
		made := dst.MakeChan[string](h.World(), 2)
		m := h.Host("db1", func(w *dst.World) {
			if err := w.FS().MkdirAll("maindir", 0o755); err != nil {
				panic(err)
			}
			if err := dst.Chdir(w.FS(), "maindir"); err != nil {
				panic(err)
			}
			if err := dst.WriteFile(w.FS(), "f", []byte("main"), 0o644); err != nil {
				panic(err)
			}
			w.Sleep(50 * time.Millisecond)
			// Its working directory is its own: "f" is maindir/f, and the
			// other process's "f" (sidedir/f) isn't here.
			if b, err := dst.ReadFile(w.FS(), "f"); string(b) != "main" || err != nil {
				panic("main's f: " + string(b))
			}
			if wd, _ := dst.Getwd(w.FS()); wd != "maindir" {
				panic("main's Getwd: " + wd)
			}
			made.Send("main")
		})
		h.Process(m, "side", func(w *dst.World) {
			if err := w.FS().MkdirAll("sidedir", 0o755); err != nil {
				panic(err)
			}
			if err := dst.Chdir(w.FS(), "sidedir"); err != nil {
				panic(err)
			}
			if err := dst.WriteFile(w.FS(), "f", []byte("side"), 0o644); err != nil {
				panic(err)
			}
			w.Sleep(50 * time.Millisecond)
			if b, err := dst.ReadFile(w.FS(), "f"); string(b) != "side" || err != nil {
				panic("side's f: " + string(b))
			}
			if wd, _ := dst.Getwd(w.FS()); wd != "sidedir" {
				panic("side's Getwd: " + wd)
			}
			// The tree is shared: main's file is there by the tree's name.
			if b, err := dst.ReadFile(w.FS(), "../maindir/f"); string(b) != "main" || err != nil {
				panic("main's f from side: " + string(b))
			}
			made.Send("side")
		})
		h.Go(func(w *dst.World) {
			made.Recv()
			made.Recv()
		})
	})
	if err != nil {
		t.Fatal(err)
	}
}

// Verifies: [start-dir] (a process starts in its start directory, and a
// restart relaunches it there, not where a Chdir of the incarnation that
// died left it)
// Fails if: a host with Dir boots anywhere else, a killed and restarted
// process comes back where it Chdir'd rather than to its start directory,
// or the start directory itself is lost (the second restart isn't where
// the first was).
func TestChdirStartDirRestart(t *testing.T) {
	err := escapeRun(func(h *Harness) {
		var m *Host
		boots := 0
		m = h.Host("db1", func(w *dst.World) {
			boots++
			switch boots {
			case 1:
				// The start directory is the process's from the boot.
				if wd, _ := dst.Getwd(w.FS()); wd != "data" {
					panic("boot 1 Getwd: " + wd)
				}
				if err := w.FS().MkdirAll(".", 0o755); err != nil {
					panic(err) // the start directory itself, from the boot
				}
				if err := dst.WriteFile(w.FS(), "f", []byte("x"), 0o644); err != nil {
					panic(err) // data/f, by the start directory
				}
				if err := dst.Chdir(w.FS(), ".."); err != nil {
					panic(err)
				}
				if wd, _ := dst.Getwd(w.FS()); wd != "." {
					panic("after Chdir(..) Getwd: " + wd)
				}
			case 2:
				// The restart is relaunched in the start directory, not
				// where the incarnation that died left its ("." above).
				if wd, _ := dst.Getwd(w.FS()); wd != "data" {
					panic("boot 2 Getwd: " + wd + " (a restart relaunches in the start directory)")
				}
				if b, err := dst.ReadFile(w.FS(), "f"); string(b) != "x" || err != nil {
					panic("boot 2's data/f: " + string(b))
				}
			}
			w.Sleep(time.Hour)
		}, Dir("data"))
		h.Go(func(w *dst.World) {
			w.Sleep(10 * time.Millisecond)
			m.Kill()
			w.Sleep(10 * time.Millisecond)
			m.PowerOn()
		})
	})
	if err != nil {
		t.Fatal(err)
	}
}

// Verifies: [start-dir] (a process's start directory is the disk's root
// by default)
// Fails if: a host without Dir doesn't start at the root.
func TestChdirStartDirDefault(t *testing.T) {
	err := escapeRun(func(h *Harness) {
		h.Host("db1", func(w *dst.World) {
			if wd, _ := dst.Getwd(w.FS()); wd != "." {
				panic("Getwd at the boot: " + wd)
			}
			if err := dst.WriteFile(w.FS(), "f", []byte("x"), 0o644); err != nil {
				panic(err)
			}
			if b, err := dst.ReadFile(w.FS(), "f"); string(b) != "x" || err != nil {
				panic("the root's f: " + string(b))
			}
		})
	})
	if err != nil {
		t.Fatal(err)
	}
}

// Verifies: [chdir] (on the real World's production filesystem Chdir is
// os.Chdir: process-wide, with os's results and errors, and Getwd and Abs
// follow it)
// Fails if: dst.Chdir on the unrooted real filesystem differs from
// os.Chdir (a directory it moves to, a file or a missing path it
// refuses), or Getwd and Abs don't follow it as os.Getwd and filepath.Abs
// do.
func TestChdirRealPassthrough(t *testing.T) {
	real := realworld.New(realworld.Options{}).FS()
	start, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(start) // the working directory is the process's: put it back
	dir, sub := t.TempDir(), t.TempDir()
	for _, d := range []string{dir, sub} {
		if err := dst.Chdir(real, d); err != nil {
			t.Fatalf("dst.Chdir(%s): %v", d, err)
		}
		wd, werr := dst.Getwd(real)
		want, oerr := os.Getwd()
		if wd != want || (werr == nil) != (oerr == nil) {
			t.Fatalf("Getwd: %q %v, os: %q %v", wd, werr, want, oerr)
		}
		abs, _ := dst.Abs(real, "f")
		if want := filepath.Join(want, "f"); abs != want {
			t.Fatalf("Abs(f): %q, want %q", abs, want)
		}
	}
	if err := dst.Chdir(real, filepath.Join(dir, "missing")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Chdir to a missing path: %v, want ENOENT", err)
	}
	f := filepath.Join(dir, "f")
	if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := dst.Chdir(real, f); !errors.Is(err, syscall.ENOTDIR) {
		t.Fatalf("Chdir to a file: %v, want ENOTDIR", err)
	}
}

// Verifies: [chdir] (a filesystem without a working directory of its own
// returns errors.ErrUnsupported)
// Fails if: dst.Chdir on a filesystem with no Chdir method (one a
// program supplies, realworld.Options.FS) returns anything else, wrapped
// in a *PathError with Op "chdir".
func TestChdirUnsupported(t *testing.T) {
	fsys := realworld.New(realworld.Options{FS: bareFS{}}).FS()
	err := dst.Chdir(fsys, "x")
	var pe *fs.PathError
	if !errors.As(err, &pe) || pe.Op != "chdir" || !errors.Is(err, errors.ErrUnsupported) {
		t.Fatalf("Chdir on a filesystem without one: %v, want a *PathError{Op: chdir} wrapping ErrUnsupported", err)
	}
}

// bareFS is a filesystem with none of the optional interfaces: no working
// directory of its own.
type bareFS struct{}

func (bareFS) OpenFile(name string, flag int, perm fs.FileMode) (dst.File, error) {
	return nil, errors.ErrUnsupported
}
func (bareFS) Mkdir(name string, perm fs.FileMode) error                  { return errors.ErrUnsupported }
func (bareFS) MkdirAll(name string, perm fs.FileMode) error               { return errors.ErrUnsupported }
func (bareFS) Remove(name string) error                                   { return errors.ErrUnsupported }
func (bareFS) RemoveAll(name string) error                                { return errors.ErrUnsupported }
func (bareFS) Rename(oldpath, newpath string) error                       { return errors.ErrUnsupported }
func (bareFS) Stat(name string) (fs.FileInfo, error)                      { return nil, errors.ErrUnsupported }
func (bareFS) ReadDir(name string) ([]fs.DirEntry, error)                 { return nil, errors.ErrUnsupported }
