// Package platformtest holds contract tests for implementations of
// package platform's interfaces.
//
// Run the same suite against a fake and the real implementation. A fake is
// a contract: it must keep what callers assume of the real one, including
// the errors the real one returns. Otherwise every test that uses the fake
// can pass on behaviour production never has.
//
// Children: TestFS
// Depends on: platform
package platformtest

import (
	"bytes"
	"errors"
	"io/fs"
	"testing"

	"github.com/prince776/go-dst-kit/platform"
)

// TestFS checks the live-view contract of a platform.FS: what a running
// process observes, without crashes. Crash behaviour can't be observed on
// a real disk from inside a test, so simfs checks that part on its own.
//
// newFS must return an empty filesystem each time it's called.
//
// Verified:
//   - [suite-catches-broken-fs] Each check in TestFS fails on an FS that breaks
//     the property it checks. This package's tests show it with deliberately
//     broken FSes.
func TestFS(t *testing.T, newFS func(t *testing.T) platform.FS) {
	t.Helper()
	for _, c := range fsChecks {
		t.Run(c.name, func(t *testing.T) { c.f(t, newFS(t)) })
	}
}

// TB is the part of testing.TB the checks use, so this package's own tests
// can run them against a recorder.
type TB interface {
	Helper()
	Fatal(args ...any)
	Fatalf(format string, args ...any)
	Cleanup(func())
}

type fsCheck struct {
	name string
	f    func(t TB, fsys platform.FS)
}

var fsChecks []fsCheck

func run(name string, f func(t TB, fsys platform.FS)) { fsChecks = append(fsChecks, fsCheck{name, f}) }

func init() {

	run("create-write-read", func(t TB, fsys platform.FS) {
		f := mustCreate(t, fsys, "a")
		mustWrite(t, f, "hello ")
		mustWrite(t, f, "world")
		wantFile(t, fsys, "a", "hello world")
	})
	run("create-truncates", func(t TB, fsys platform.FS) {
		f := mustCreate(t, fsys, "a")
		mustWrite(t, f, "old contents")
		mustClose(t, f)
		mustCreate(t, fsys, "a")
		wantFile(t, fsys, "a", "")
	})
	run("open-append-appends", func(t TB, fsys platform.FS) {
		f := mustCreate(t, fsys, "a")
		mustWrite(t, f, "one,")
		mustClose(t, f)
		g, err := fsys.OpenAppend("a")
		if err != nil {
			t.Fatalf("OpenAppend: %v", err)
		}
		mustWrite(t, g, "two")
		wantFile(t, fsys, "a", "one,two")
	})
	run("missing-is-not-exist", func(t TB, fsys platform.FS) {
		if fsys.Exists("nope") {
			t.Fatal("Exists(nope) = true on an empty FS")
		}
		if _, err := fsys.ReadFile("nope"); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("ReadFile(nope) error = %v, want fs.ErrNotExist", err)
		}
		if _, err := fsys.OpenAppend("nope"); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("OpenAppend(nope) error = %v, want fs.ErrNotExist", err)
		}
		if err := fsys.Rename("nope", "b"); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("Rename(nope) error = %v, want fs.ErrNotExist", err)
		}
		if err := fsys.Remove("nope"); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("Remove(nope) error = %v, want fs.ErrNotExist", err)
		}
	})
	run("rename-replaces", func(t TB, fsys platform.FS) {
		a := mustCreate(t, fsys, "a")
		mustWrite(t, a, "new")
		b := mustCreate(t, fsys, "b")
		mustWrite(t, b, "old")
		if err := fsys.Rename("a", "b"); err != nil {
			t.Fatalf("Rename: %v", err)
		}
		if fsys.Exists("a") {
			t.Fatal("a still exists after Rename(a, b)")
		}
		wantFile(t, fsys, "b", "new")
	})
	run("remove-removes", func(t TB, fsys platform.FS) {
		mustCreate(t, fsys, "a")
		if err := fsys.Remove("a"); err != nil {
			t.Fatalf("Remove: %v", err)
		}
		if fsys.Exists("a") {
			t.Fatal("a exists after Remove")
		}
	})
	run("truncate-shrinks", func(t TB, fsys platform.FS) {
		f := mustCreate(t, fsys, "a")
		mustWrite(t, f, "0123456789")
		if err := f.Truncate(4); err != nil {
			t.Fatalf("Truncate: %v", err)
		}
		mustWrite(t, f, "xy")
		wantFile(t, fsys, "a", "0123xy")
	})
	run("sync-keeps-contents", func(t TB, fsys platform.FS) {
		f := mustCreate(t, fsys, "a")
		mustWrite(t, f, "data")
		if err := f.Sync(); err != nil {
			t.Fatalf("Sync: %v", err)
		}
		if err := fsys.SyncDir(); err != nil {
			t.Fatalf("SyncDir: %v", err)
		}
		wantFile(t, fsys, "a", "data")
	})
	run("write-copies-buffer", func(t TB, fsys platform.FS) {
		f := mustCreate(t, fsys, "a")
		buf := []byte("abc")
		mustWriteBytes(t, f, buf)
		buf[0] = 'X'
		wantFile(t, fsys, "a", "abc")
	})
	run("closed-file-fails", func(t TB, fsys platform.FS) {
		f := mustCreate(t, fsys, "a")
		mustClose(t, f)
		if _, err := f.Write([]byte("x")); err == nil {
			t.Fatal("Write after Close succeeded")
		}
	})
}

func mustCreate(t TB, fsys platform.FS, name string) platform.File {
	t.Helper()
	f, err := fsys.Create(name)
	if err != nil {
		t.Fatalf("Create(%s): %v", name, err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

func mustWrite(t TB, f platform.File, s string) { t.Helper(); mustWriteBytes(t, f, []byte(s)) }

func mustWriteBytes(t TB, f platform.File, p []byte) {
	t.Helper()
	n, err := f.Write(p)
	if err != nil || n != len(p) {
		t.Fatalf("Write = %d, %v; want %d, nil", n, err, len(p))
	}
}

func mustClose(t TB, f platform.File) {
	t.Helper()
	if err := f.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func wantFile(t TB, fsys platform.FS, name, want string) {
	t.Helper()
	if !fsys.Exists(name) {
		t.Fatalf("%s doesn't exist", name)
	}
	got, err := fsys.ReadFile(name)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", name, err)
	}
	if !bytes.Equal(got, []byte(want)) {
		t.Fatalf("%s = %q, want %q", name, got, want)
	}
}
