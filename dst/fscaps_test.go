package dst_test

import (
	"bytes"
	"io"
	"io/fs"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/realworld"
)

type capA interface{ A() string }

type hasA struct{}

func (hasA) A() string { return "a" }

type wrapAny struct{ in any }

func (w wrapAny) Unwrap() any { return w.in }

type wrapFS struct{ dst.FS }

func (w wrapFS) Unwrap() dst.FS { return w.FS }

type wrapFile struct{ dst.File }

func (w wrapFile) Unwrap() dst.File { return w.File }

// bareFile is a File with no capability: its contents, and its Syncs.
type bareFile struct {
	dst.File // nil: only the methods below are used
	data     []byte
	syncs    int
}

func (f *bareFile) Sync() error                { f.syncs++; return nil }
func (f *bareFile) Stat() (fs.FileInfo, error) { return sized(len(f.data)), nil }
func (f *bareFile) ReadAt(p []byte, off int64) (int, error) {
	n := copy(p, f.data[off:])
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

type sized int

func (s sized) Size() int64 { return int64(s) }
func (sized) Name() string  { return "bare" }
func (sized) Mode() fs.FileMode {
	return 0
}
func (sized) ModTime() (t time.Time) { return }
func (sized) IsDir() bool            { return false }
func (sized) Sys() any               { return nil }

// capFile has Fdatasync and Preallocate of its own.
type capFile struct {
	bareFile
	datasyncs, preallocs int
}

func (f *capFile) Fdatasync() error               { f.datasyncs++; return nil }
func (f *capFile) Preallocate(off, n int64) error { f.preallocs++; return nil }

// Verifies: [as-unwraps] [capabilities-fall-back]
// Fails if: As misses a T in v itself or behind any kind of Unwrap (any,
// FS, File, two deep), or finds one that isn't there; or a dst helper
// misses a capability behind a wrapper (LockFile and FreeSpace on a
// wrapped real filesystem, Fdatasync and Preallocate on a wrapped file
// that has them); or a helper's fallback on a file without the
// capability isn't Sync, nothing, unknown, or the contents. (Fdatasync
// and MmapRead on a real file are run, not judged: their fallbacks look
// the same.)
func TestAsAndCapabilities(t *testing.T) {
	if a, ok := dst.As[capA](hasA{}); !ok || a.A() != "a" {
		t.Error("As misses a T in v itself")
	}
	if _, ok := dst.As[capA](wrapAny{wrapAny{hasA{}}}); !ok {
		t.Error("As misses a T two Unwraps deep")
	}
	if _, ok := dst.As[capA](wrapAny{nil}); ok {
		t.Error("As found a T that isn't there")
	}

	w := realworld.New(realworld.Options{Dir: t.TempDir()})
	fsys := wrapFS{w.FS()}
	unlock, err := dst.LockFile(fsys, "LOCK")
	if err != nil {
		t.Errorf("LockFile behind an Unwrap() FS: %v", err)
	} else {
		unlock()
	}
	if _, ok := dst.FreeSpace(fsys); !ok {
		t.Error("FreeSpace behind an Unwrap() FS doesn't know")
	}
	if err := dst.WriteFile(w.FS(), "f", []byte("contents"), 0o644); err != nil {
		t.Fatal(err)
	}
	of, err := dst.Open(w.FS(), "f")
	if err != nil {
		t.Fatal(err)
	}
	defer of.Close()
	f := wrapFile{of}
	if err := dst.Fdatasync(f); err != nil {
		t.Errorf("Fdatasync on a wrapped real file: %v", err)
	}
	data, unmap, err := dst.MmapRead(f)
	if err != nil || string(data) != "contents" {
		t.Errorf("MmapRead on a wrapped real file: %q, %v", data, err)
	} else if err := unmap(); err != nil {
		t.Errorf("unmap: %v", err)
	}

	cf := &capFile{}
	if dst.Fdatasync(wrapFile{cf}); cf.datasyncs != 1 || cf.syncs != 0 {
		t.Errorf("Fdatasync behind an Unwrap() File: %d Fdatasyncs, %d Syncs", cf.datasyncs, cf.syncs)
	}
	if dst.Preallocate(wrapFile{cf}, 0, 1); cf.preallocs != 1 {
		t.Errorf("Preallocate behind an Unwrap() File: %d calls", cf.preallocs)
	}

	bare := &bareFile{data: []byte("bare contents")}
	if err := dst.Fdatasync(bare); err != nil || bare.syncs != 1 {
		t.Errorf("Fdatasync's fallback: %v, %d Syncs, want 1", err, bare.syncs)
	}
	if err := dst.Preallocate(bare, 0, 100); err != nil {
		t.Errorf("Preallocate's fallback: %v, want nothing", err)
	}
	if _, ok := dst.FreeSpace(bareFS{}); ok {
		t.Error("FreeSpace's fallback knows")
	}
	if data, _, err := dst.MmapRead(bare); err != nil || !bytes.Equal(data, bare.data) {
		t.Errorf("MmapRead's fallback: %q, %v", data, err)
	}
}

// bareFS is an FS with no capability.
type bareFS struct{ dst.FS }
