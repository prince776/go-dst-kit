package platformtest

import (
	"fmt"
	"io/fs"
	"testing"

	"github.com/prince776/go-dst-kit/platform"
)

// memFS is a minimal in-memory FS. With brk empty it is correct; otherwise
// it breaks one property, to prove the suite notices.
type memFS struct {
	files map[string]*memData
	brk   string
}

type memData struct{ data []byte }

// memFile is a handle; several handles can share one file's data.
type memFile struct {
	fs     *memFS
	d      *memData
	closed bool
}

func newMem(brk string) *memFS { return &memFS{files: map[string]*memData{}, brk: brk} }

func (m *memFS) Create(name string) (platform.File, error) {
	if old, ok := m.files[name]; ok && m.brk == "create-keeps-data" {
		return &memFile{fs: m, d: old}, nil
	}
	d := &memData{}
	m.files[name] = d
	return &memFile{fs: m, d: d}, nil
}

func (m *memFS) OpenAppend(name string) (platform.File, error) {
	f, ok := m.files[name]
	if !ok {
		if m.brk == "wrong-not-exist" {
			return nil, fmt.Errorf("no such file")
		}
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	if m.brk == "open-truncates" {
		f.data = nil
	}
	return &memFile{fs: m, d: f}, nil
}

func (m *memFS) ReadFile(name string) ([]byte, error) {
	f, ok := m.files[name]
	if !ok {
		return nil, &fs.PathError{Op: "read", Path: name, Err: fs.ErrNotExist}
	}
	return append([]byte{}, f.data...), nil
}

func (m *memFS) Exists(name string) bool { _, ok := m.files[name]; return ok }

func (m *memFS) Rename(a, b string) error {
	f, ok := m.files[a]
	if !ok {
		return &fs.PathError{Op: "rename", Path: a, Err: fs.ErrNotExist}
	}
	if m.brk != "rename-copies" {
		delete(m.files, a)
	}
	if m.brk != "rename-keeps-target" || m.files[b] == nil {
		m.files[b] = f
	}
	return nil
}

func (m *memFS) Remove(name string) error {
	if _, ok := m.files[name]; !ok {
		return &fs.PathError{Op: "remove", Path: name, Err: fs.ErrNotExist}
	}
	if m.brk != "remove-noop" {
		delete(m.files, name)
	}
	return nil
}

func (m *memFS) SyncDir() error { return nil }

func (f *memFile) Write(p []byte) (int, error) {
	if f.closed && f.fs.brk != "closed-writes" {
		return 0, fs.ErrClosed
	}
	if f.fs.brk == "write-aliases" && len(f.d.data) == 0 {
		f.d.data = p // keeps the caller's buffer
		return len(p), nil
	}
	if f.fs.brk == "write-overwrites" {
		f.d.data = append([]byte{}, p...)
		return len(p), nil
	}
	f.d.data = append(f.d.data, p...)
	return len(p), nil
}

func (f *memFile) Truncate(n int64) error {
	if f.fs.brk != "truncate-noop" && int(n) < len(f.d.data) {
		f.d.data = f.d.data[:n]
	}
	return nil
}

func (f *memFile) Sync() error {
	if f.fs.brk == "sync-clears" {
		f.d.data = nil
	}
	return nil
}

func (f *memFile) Close() error { f.closed = true; return nil }

// recorder is a TB that stops a check at its first failure and remembers
// that it failed.
type recorder struct {
	failed   bool
	cleanups []func()
}

type stop struct{}

func (r *recorder) Helper()               {}
func (r *recorder) Fatal(...any)          { r.failed = true; panic(stop{}) }
func (r *recorder) Fatalf(string, ...any) { r.failed = true; panic(stop{}) }
func (r *recorder) Cleanup(f func())      { r.cleanups = append(r.cleanups, f) }

func runCheck(c fsCheck, fsys platform.FS) (failed bool) {
	r := &recorder{}
	defer func() {
		if p := recover(); p != nil {
			if _, ok := p.(stop); !ok {
				panic(p)
			}
		}
		for _, f := range r.cleanups {
			f()
		}
		failed = r.failed
	}()
	c.f(r, fsys)
	return false
}

func TestSuitePassesOnACorrectFS(t *testing.T) {
	TestFS(t, func(*testing.T) platform.FS { return newMem("") })
}

// TestLaw_SuiteCatchesBrokenFs runs every check against FSes that each
// break one property, and requires the check for that property to fail.
func TestLaw_SuiteCatchesBrokenFs(t *testing.T) {
	cases := map[string]string{
		"write-overwrites":    "create-write-read",
		"create-keeps-data":   "create-truncates",
		"open-truncates":      "open-append-appends",
		"wrong-not-exist":     "missing-is-not-exist",
		"rename-copies":       "rename-replaces",
		"rename-keeps-target": "rename-replaces",
		"remove-noop":         "remove-removes",
		"truncate-noop":       "truncate-shrinks",
		"sync-clears":         "sync-keeps-contents",
		"write-aliases":       "write-copies-buffer",
		"closed-writes":       "closed-file-fails",
	}
	checked := map[string]bool{}
	for brk, want := range cases {
		checked[want] = true
		var found bool
		for _, c := range fsChecks {
			if c.name == want {
				found = true
				if !runCheck(c, newMem(brk)) {
					t.Errorf("an FS with %s passed the %s check", brk, want)
				}
			}
		}
		if !found {
			t.Errorf("no check named %s", want)
		}
	}
	for _, c := range fsChecks {
		if !checked[c.name] {
			t.Errorf("check %s has no broken FS proving it can fail", c.name)
		}
	}
}
