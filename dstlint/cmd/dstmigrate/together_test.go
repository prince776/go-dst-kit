package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

// tree writes files into a module that requires the kit, and builds the
// tool; run runs a command there and returns its output and exit status.
func tree(t *testing.T, files map[string]string) (dir string, run func(name string, args ...string) (string, int)) {
	t.Helper()
	_, here, _, _ := runtime.Caller(0)
	kit := filepath.Join(filepath.Dir(here), "..", "..", "..")
	dir = t.TempDir()
	files["go.mod"] = "module example.com/tree\n\ngo 1.25.0\n\nrequire github.com/prince776/go-dst-kit v0.0.0\n\nreplace github.com/prince776/go-dst-kit => " + kit + "\n"
	for name, src := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	build := exec.Command("go", "build", "-o", filepath.Join(dir, "dstmigrate"), ".")
	build.Dir = filepath.Dir(here)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	return dir, func(name string, args ...string) (string, int) {
		t.Helper()
		cmd := exec.Command(name, args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil && cmd.ProcessState == nil {
			t.Fatalf("%s %v: %v", name, args, err)
		}
		return string(out), cmd.ProcessState.ExitCode()
	}
}

const (
	togetherLib = `package lib

import (
	"os"
	"os/signal"
)

type Box struct {
	C chan int
}

func New() *Box {
	b := &Box{C: make(chan int, 2)}
	b.C <- 1
	return b
}

func Ch() <-chan int {
	c := make(chan int, 1)
	c <- 42
	return c
}

func Fill(c chan int) { c <- 7 }

func Watch(sigs chan os.Signal) { signal.Notify(sigs) }
`
	togetherMain = `package main

import (
	"fmt"
	"os"

	"example.com/tree/lib"
)

func main() {
	select {
	case v := <-lib.Ch():
		fmt.Println(v)
	}
	fmt.Println(<-lib.Ch())
	b := lib.New()
	b.C <- 2
	fmt.Println(<-b.C, len(b.C))
	mine := make(chan int, 1)
	lib.Fill(mine)
	got := lib.Ch()
	fmt.Println(<-mine, <-got)
	sigs := make(chan os.Signal, 1)
	lib.Watch(sigs)
	select {
	case <-sigs:
	case <-b.C:
	default:
		// Nothing arrived.
	}
	select {
	case v := <-b.C:
		fmt.Println("then", v)
	default:
		// Nothing to do.
	}
	fmt.Println("done")
}
`
)

// Verifies: [migrates-together]
// Fails if: a package's use of a channel that another package of the run
// declares (a function's result, a field, a parameter) doesn't compile, or
// is wrapped in dst.RecvOnly though the run retypes it, or a channel that
// stays raw there (signal.Notify's) is used as a dst.Chan; or the program
// prints something else; or a comment alone in a default leaves the tool's
// marker behind.
func TestMigratesTogether(t *testing.T) {
	for _, order := range [][]string{{"./lib", "."}, {".", "./lib"}, {"-tests", "./..."}} {
		files := map[string]string{"main.go": togetherMain, "lib/lib.go": togetherLib}
		if order[0] == "-tests" { // else a test file isn't rewritten
			files["lib/lib_test.go"] = "package lib\n\nimport \"testing\"\n\nfunc TestCh(t *testing.T) {\n\tif <-Ch() != 42 {\n\t\tt.Fatal()\n\t}\n}\n"
		}
		dir, run := tree(t, files)
		want, code := run("go", "run", ".")
		if code != 0 {
			t.Fatalf("the original: %s", want)
		}
		report, code := run(filepath.Join(dir, "dstmigrate"), append([]string{"-world", "main=dst.Current()"}, order...)...)
		src, _ := os.ReadFile(filepath.Join(dir, "main.go"))
		lib, _ := os.ReadFile(filepath.Join(dir, "lib", "lib.go"))
		if code != 3 { // only the __w left
			t.Fatalf("%v: exit %d, want 3 (only __w left)\n%s\n%s\n%s", order, code, report, src, lib)
		}
		for _, bad := range []string{`RecvOnly\[int\]`, `__dstNoElse`} {
			if regexp.MustCompile(bad).Match(src) {
				t.Errorf("%v: %s in\n%s", order, bad, src)
			}
		}
		for _, c := range []string{"// Nothing arrived.", "// Nothing to do."} {
			if !strings.Contains(string(src), c) {
				t.Errorf("%v: the comment %q is gone:\n%s", order, c, src)
			}
		}
		for _, f := range []string{"main.go", "lib/lib.go"} {
			p := filepath.Join(dir, filepath.FromSlash(f))
			b, _ := os.ReadFile(p)
			os.WriteFile(p, []byte(strings.ReplaceAll(string(b), "__w", "dst.Current()")), 0o644)
		}
		if got, code := run("go", "run", "."); code != 0 || got != want {
			t.Errorf("%v: the migrated program (exit %d) prints\n%s\nthe original\n%s\n%s\n%s", order, code, got, want, src, lib)
		}
	}
}

// Verifies: [migrates-together]
// Fails if: migrating a package without one that uses its channels, or the
// user after it, doesn't say to name both in one run, or exits 0.
func TestMigratesApartSaysTogether(t *testing.T) {
	dir, run := tree(t, map[string]string{"main.go": "package main\n\nimport \"example.com/tree/lib\"\n\nfunc main() { println(<-lib.Ch()) }\n", "lib/lib.go": togetherLib})
	for _, pkg := range []string{"./lib", "."} {
		out, code := run(filepath.Join(dir, "dstmigrate"), pkg)
		if code != 1 || !strings.Contains(out, "in one run") {
			t.Errorf("dstmigrate %s: exit %d, want 1 and advice to migrate both in one run:\n%s", pkg, code, out)
		}
	}
}
