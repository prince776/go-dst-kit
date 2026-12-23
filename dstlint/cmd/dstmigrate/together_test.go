package main

import (
	"fmt"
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

// Verifies: [migrates-together]
// Fails if: a channel stays raw in one package (signal.Notify's, five
// packages down) and is retyped in one that hands it there, which depends
// on the order the packages load in with -tests; or a channel is retyped
// that is handed to a parameter whose named type stays raw, with methods
// or of a package outside the run; or one that stays raw is used as a
// dst.Chan through a dot import.
func TestMigratesTogetherKeepsRaw(t *testing.T) {
	empty := "import \"testing\"\n\nfunc TestX(t *testing.T) {}\n"
	files := map[string]string{
		"named/lib/lib.go": "package lib\n\ntype Events chan int\n\nfunc (e Events) Push(v int) { e <- v }\n\nfunc Fill(e Events) { e.Push(1) }\n",
		"named/a/a.go":     "package a\n\nimport \"example.com/tree/named/lib\"\n\nfunc Run() int {\n\tmine := make(chan int, 1)\n\tlib.Fill(mine)\n\treturn <-mine\n}\n",
		"outside/x/x.go":   "package x\n\ntype Done chan any\n",
		"outside/lib/l.go": "package lib\n\nimport \"example.com/tree/outside/x\"\n\nfunc F(d x.Done) { close(d) }\n",
		"outside/a/a.go":   "package a\n\nimport \"example.com/tree/outside/lib\"\n\nfunc Run() {\n\tc := make(chan any)\n\tlib.F(c)\n\t<-c\n}\n",
		"dot/lib/lib.go":   "package lib\n\nimport (\n\t\"os\"\n\t\"os/signal\"\n)\n\nvar Sigs = make(chan os.Signal, 1)\n\nfunc Watch() { signal.Notify(Sigs) }\n",
		"dot/a/a.go":       "package a\n\nimport . \"example.com/tree/dot/lib\"\n\nfunc Run() { <-Sigs }\n",
	}
	// p1 hands its channel to p2, and so on to p6, which hands it to
	// signal.Notify: a user loads before what it uses.
	for i := 1; i <= 6; i++ {
		body := fmt.Sprintf("import (\n\t\"os\"\n\n\t\"example.com/tree/order/p%[1]d\"\n)\n\nfunc F(c chan os.Signal) { p%[1]d.F(c) }\n", i+1)
		switch i {
		case 1:
			body = "import (\n\t\"os\"\n\n\t\"example.com/tree/order/p2\"\n)\n\nfunc Run() {\n\tc := make(chan os.Signal, 1)\n\tp2.F(c)\n\t<-c\n}\n"
		case 6:
			body = "import (\n\t\"os\"\n\t\"os/signal\"\n)\n\nfunc F(c chan os.Signal) { signal.Notify(c, os.Interrupt) }\n"
		}
		files[fmt.Sprintf("order/p%[1]d/p.go", i)] = fmt.Sprintf("package p%d\n\n", i) + body
		files[fmt.Sprintf("order/p%[1]d/p_test.go", i)] = fmt.Sprintf("package p%d\n\n", i) + empty
	}
	dir, run := tree(t, files)
	report, code := run(filepath.Join(dir, "dstmigrate"), "-tests", "./order/...", "./named/...", "./outside/lib", "./outside/a", "./dot/...")
	if code != 0 && code != 3 {
		t.Fatalf("exit %d\n%s", code, report)
	}
	for f, raw := range map[string]string{"order/p1/p.go": "make(chan os.Signal, 1)", "named/a/a.go": "make(chan int, 1)", "outside/a/a.go": "make(chan any)", "dot/a/a.go": "<-Sigs"} {
		if b, _ := os.ReadFile(filepath.Join(dir, filepath.FromSlash(f))); !strings.Contains(string(b), raw) {
			t.Errorf("%s: want %q kept:\n%s", f, raw, b)
		}
	}
}

// Verifies: [migrates-together]
// Fails if: what a file that uses cgo declares, which is not rewritten, is
// taken for retyped by another package of the run.
func TestMigratesTogetherCgo(t *testing.T) {
	dir, run := tree(t, map[string]string{
		"lib/lib.go": "package lib\n\n// int one(void) { return 1; }\nimport \"C\"\n\nfunc Ch() chan int {\n\tc := make(chan int, 1)\n\tc <- int(C.one())\n\treturn c\n}\n\nfunc Fill(c chan int) { c <- 1 }\n",
		"a/a.go":     "package a\n\nimport \"example.com/tree/lib\"\n\nfunc Run() int {\n\tmine := make(chan int, 1)\n\tlib.Fill(mine)\n\treturn <-mine + <-lib.Ch()\n}\n",
	})
	if out, code := run("go", "build", "./..."); code != 0 {
		t.Skipf("no cgo here: %s", out)
	}
	report, code := run(filepath.Join(dir, "dstmigrate"), "./...")
	b, _ := os.ReadFile(filepath.Join(dir, "a", "a.go"))
	if out, vet := run("go", "vet", "./..."); code != 0 || vet != 0 {
		t.Errorf("exit %d, vet:\n%s\n%s\n%s", code, out, report, b)
	}
}
