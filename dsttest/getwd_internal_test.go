package dsttest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/realworld"
)

// Verifies: [getwd-abs]
// Fails if: on the real World's production filesystem dst.Getwd or
// dst.Abs differs from os.Getwd or filepath.Abs (before or after a
// Chdir); on a simulated disk or a rooted real one Getwd isn't "." or Abs
// isn't the cleaned name, a file written under dst.Abs's name can't be
// read by the original name, an absolute name isn't still rejected, or
// the rejection of filepath.Abs's name (the trial's "path escapes from
// parent") doesn't name dst.Abs as the remedy.
func TestGetwdAbs(t *testing.T) {
	// The real World: os's and filepath's own answers.
	real := realworld.New(realworld.Options{}).FS()
	for _, dir := range []string{t.TempDir(), t.TempDir()} {
		t.Chdir(dir)
		got, err := dst.Getwd(real)
		want, werr := os.Getwd()
		if got != want || (err == nil) != (werr == nil) {
			t.Errorf("real Getwd: %q %v, os: %q %v", got, err, want, werr)
		}
		for _, name := range []string{"wal", "data/../wal", "", "/abs/x"} {
			got, err := dst.Abs(real, name)
			want, werr := filepath.Abs(name)
			if got != want || (err == nil) != (werr == nil) {
				t.Errorf("real Abs(%q): %q %v, filepath: %q %v", name, got, err, want, werr)
			}
		}
	}
	// A rooted real World and a simulated disk: the root is ".".
	check := func(where string, fsys dst.FS) {
		if wd, err := dst.Getwd(fsys); wd != "." || err != nil {
			t.Errorf("%s: Getwd %q %v, want \".\"", where, wd, err)
		}
		for name, want := range map[string]string{"wal": "wal", "data/../wal": "wal", "": ".", "./": ".", "/abs/x": "/abs/x"} {
			if got, err := dst.Abs(fsys, name); got != want || err != nil {
				t.Errorf("%s: Abs(%q) %q %v, want %q", where, name, got, err, want)
			}
		}
		dir, _ := dst.Abs(fsys, "data/../wal")
		if err := fsys.MkdirAll(dir, 0o755); err != nil {
			t.Errorf("%s: MkdirAll(Abs name): %v", where, err)
		}
		if err := dst.WriteFile(fsys, filepath.Join(dir, "seg"), []byte("x"), 0o644); err != nil {
			t.Errorf("%s: WriteFile under the Abs name: %v", where, err)
		}
		if b, err := dst.ReadFile(fsys, "wal/seg"); string(b) != "x" || err != nil {
			t.Errorf("%s: the original name doesn't reach the file: %q %v", where, b, err)
		}
		// The trial's mistake: the test process's absolute path escapes,
		// and the error says what to use.
		osAbs, _ := filepath.Abs("wal")
		if err := fsys.MkdirAll(osAbs, 0o755); err == nil || !strings.Contains(err.Error(), "escapes from parent") || !strings.Contains(err.Error(), "dst.Abs") {
			t.Errorf("%s: MkdirAll(filepath.Abs name): %v, want the escape naming dst.Abs", where, err)
		}
	}
	check("rooted real World", realworld.New(realworld.Options{Dir: t.TempDir()}).FS())
	err := escapeRun(func(h *Harness) {
		h.Host("db1", func(w *dst.World) {
			check("simulated disk", w.FS())
			w.Sleep(time.Hour)
		})
	})
	if err != nil {
		t.Fatal(err)
	}
}
