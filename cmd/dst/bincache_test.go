package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// keyModule is a module with package p (a test, and a dependency d with
// its own test file) for the binary cache key's tests.
func keyModule(t *testing.T) (dir string, a replayArgs) {
	t.Helper()
	if testing.Short() {
		t.Skip("runs go list")
	}
	dir = t.TempDir()
	write := func(name, text string) {
		p := filepath.Join(dir, name)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module kt\n\ngo 1.25\n")
	write("d/d.go", "package d\n\nfunc D() int { return 1 }\n")
	write("d/d_test.go", "package d\n\nimport \"testing\"\n\nfunc TestD(t *testing.T) {}\n")
	write("p/p.go", "package p\n\nimport \"kt/d\"\n\nfunc F() int { return d.D() }\n")
	write("p/p_test.go", "package p\n\nimport (\n\t_ \"embed\"\n\t\"testing\"\n)\n\n//go:embed data.txt\nvar data string\n\nfunc TestF(t *testing.T) { _ = data }\n")
	write("p/data.txt", "one\n")
	return dir, replayArgs{pkg: "kt/p"}
}

func keyOf(t *testing.T, dir string, a replayArgs) string {
	t.Helper()
	k, _, err := sourceKey(context.Background(), dir, a)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func edit(t *testing.T, dir, name, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Verifies: [at-is-the-step]
// Fails if: the cached test binary's key ignores a test's embedded file
// (an edit of it reuses the stale binary), a GOEXPERIMENT setting, or the
// package's own test file; or it changes with a dependency's _test.go
// (which isn't part of the binary).
func TestBinaryKeyCoversWhatTheBinaryReads(t *testing.T) {
	dir, a := keyModule(t)
	base := keyOf(t, dir, a)
	if keyOf(t, dir, a) != base {
		t.Fatal("the key isn't stable")
	}
	edit(t, dir, "p/data.txt", "two\n")
	if k := keyOf(t, dir, a); k == base {
		t.Errorf("a test embed edit left the key as it was")
	}
	edit(t, dir, "p/data.txt", "one\n")
	if keyOf(t, dir, a) != base {
		t.Fatal("undoing the edit didn't restore the key")
	}
	edit(t, dir, "d/d_test.go", "package d\n\nimport \"testing\"\n\nfunc TestD(t *testing.T) {}\nfunc TestD2(t *testing.T) {}\n")
	if k := keyOf(t, dir, a); k != base {
		t.Errorf("a dependency's _test.go file changed the key")
	}
	edit(t, dir, "p/p_test.go", "package p\n\nimport (\n\t_ \"embed\"\n\t\"testing\"\n)\n\n//go:embed data.txt\nvar data string\n\nfunc TestF(t *testing.T) { _ = data; _ = 1 }\n")
	if k := keyOf(t, dir, a); k == base {
		t.Errorf("the package's own test edit left the key as it was")
	}
	edit(t, dir, "p/p_test.go", "package p\n\nimport (\n\t_ \"embed\"\n\t\"testing\"\n)\n\n//go:embed data.txt\nvar data string\n\nfunc TestF(t *testing.T) { _ = data }\n")
	t.Setenv("GOEXPERIMENT", "jsonv2")
	if k := keyOf(t, dir, a); k == base {
		t.Errorf("GOEXPERIMENT didn't change the key")
	}
}

// Verifies: [at-is-the-step]
// Fails if: an edit of a cgo C file or header (compiled into the binary)
// leaves the key as it was.
func TestBinaryKeyCoversCgoFiles(t *testing.T) {
	dir, a := keyModule(t)
	if _, err := exec.LookPath("clang"); err != nil {
		if _, err := exec.LookPath("gcc"); err != nil {
			t.Skip("no C compiler")
		}
	}
	t.Setenv("CGO_ENABLED", "1")
	edit(t, dir, "p/c.go", "package p\n\n// int one(void);\nimport \"C\"\n\nfunc One() int { return int(C.one()) }\n")
	edit(t, dir, "p/c.c", "int one(void) { return 1; }\n")
	edit(t, dir, "p/c.h", "#define X 1\n")
	base := keyOf(t, dir, a)
	edit(t, dir, "p/c.c", "int one(void) { return 2; }\n")
	if k := keyOf(t, dir, a); k == base {
		t.Errorf("a .c edit left the key as it was")
	}
	edit(t, dir, "p/c.c", "int one(void) { return 1; }\n")
	edit(t, dir, "p/c.h", "#define X 2\n")
	if k := keyOf(t, dir, a); k == base {
		t.Errorf("a .h edit left the key as it was")
	}
}

// Verifies: [at-is-the-step]
// Fails if: running from outside the test's module gives go's own dump
// (with its "go get" advice) and not a hint to run dst from the module or
// pass -dir.
func TestWrongDirectoryGivesAHint(t *testing.T) {
	if testing.Short() {
		t.Skip("runs go list")
	}
	_, a := keyModule(t)
	_, _, err := sourceKey(context.Background(), t.TempDir(), a)
	if err == nil {
		t.Fatal("no error from outside the module")
	}
	msg := err.Error()
	if !strings.Contains(msg, "run dst from the module that has the test, or pass -dir") || strings.Contains(msg, "go get") {
		t.Errorf("the error:\n%s", msg)
	}
}

// Verifies: [at-is-the-step]
// Fails if: an edit made while the binary is building is stored under the
// key the sources had before it (the binary is then stale for them), or
// pruneOld removes a binary younger than ten minutes or the one kept.
func TestBinaryBuiltDuringAnEditIsNotStaleAndPruneSpares(t *testing.T) {
	dir, a := keyModule(t)
	bundle := t.TempDir()
	first := true
	afterBuild = func() {
		if first {
			first = false
			edit(t, dir, "d/d.go", "package d\n\nfunc D() int { return 2 }\n")
		}
	}
	defer func() { afterBuild = nil }()
	bin, _, built, err := testBinary(context.Background(), bundle, dir, a)
	if err != nil || !built {
		t.Fatalf("testBinary: built %v, %v", built, err)
	}
	want := keyOf(t, dir, a)
	if !strings.HasSuffix(bin, want+".test") {
		t.Errorf("the binary is %s; the sources now hash to %s", filepath.Base(bin), want)
	}
	cache := filepath.Dir(bin)
	oldBin := filepath.Join(cache, "old.test")
	youngBin := filepath.Join(cache, "young.test")
	for _, p := range []string{oldBin, youngBin} {
		os.WriteFile(p, []byte("x"), 0o755)
	}
	hour := time.Now().Add(-time.Hour)
	os.Chtimes(oldBin, hour, hour)
	pruneOld(cache, ".test", bin, time.Now())
	if _, err := os.Stat(oldBin); err == nil {
		t.Errorf("an old binary stayed")
	}
	if _, err := os.Stat(youngBin); err != nil {
		t.Errorf("a young binary was removed")
	}
	if _, err := os.Stat(bin); err != nil {
		t.Errorf("the kept binary was removed")
	}
}
