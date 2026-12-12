package modelprobe

// The probes' common part: each test's output is compared with main's
// recorded output (testdata/NAME.golden), in this process and, in a -race
// build, again in a child process with race detection on.

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

var record = flag.Bool("probe.record", false, "write each probe's output as its golden (only on main's code: the goldens are main's)")

// childEnv marks the child process a probe runs itself in with race
// detection on: it prints its output between the markers and compares
// nothing.
const childEnv = "DST_MODELPROBE_CHILD"

// raceEnv is sched.RaceEnv, spelled out so the probes build on main's
// code too, where they are recorded (sched_test.go checks it).
const raceEnv = "DST_EXECUTION_RACE"

// childCheck, if set, checks that a child runs with race detection on
// (sched_test.go: main's code, where the goldens are recorded, has none).
var childCheck func() error

const (
	beginMark = "<<<MODELPROBE"
	endMark   = "MODELPROBE>>>"
)

// check compares a probe's output with its golden, here and (in a -race
// build, with race detection off here) in a child with it on.
func check(t *testing.T, name string, produce func(t *testing.T) string) {
	t.Helper()
	got := produce(t)
	if os.Getenv(childEnv) != "" {
		if childCheck != nil {
			if err := childCheck(); err != nil {
				fmt.Printf("the child's race detection: %v\n", err) // no output: the parent fails
				return
			}
		}
		fmt.Printf("%s\n%s%s\n", beginMark, got, endMark)
		return
	}
	path := filepath.Join("testdata", name+".golden")
	if *record {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	mode := "without -race"
	if raceBuild {
		mode = "under -race, race detection off"
	}
	compare(t, name, mode, string(want), got)
	if raceBuild {
		compare(t, name, "under -race, race detection on", string(want), runChild(t))
	}
}

// runChild runs the calling test in a child process with race detection
// on and returns what its probe printed. The child's own verdict is not
// the probe's: its race detector's reports (the kit's, before the filter
// drops them) go to a log of their own and are no concern here.
func runChild(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$", "-test.count=1", "-test.v")
	cmd.Env = append(os.Environ(), childEnv+"=1", raceEnv+"=1",
		"GORACE=log_path="+filepath.Join(dir, "race")+" halt_on_error=0 exitcode=0")
	out, _ := cmd.CombinedOutput()
	s := string(out)
	i, j := strings.Index(s, beginMark+"\n"), strings.Index(s, endMark)
	if i < 0 || j < i {
		t.Fatalf("the child with race detection on printed no probe output:\n%s", s)
	}
	return s[i+len(beginMark)+1 : j]
}

// normFunc is a function's name as the probes print it, the same on
// every Go version: a closure's name ("F.func1.2", or with F's closure
// inlined into G as Go 1.25 names it "G.F.func3.1"; "F.1" for one
// inlined in a generic or range-over-func body) is its enclosing named
// function's with ".func" and no package ("F.func"): Go numbers closures
// differently by version and by what it inlined, and Go 1.25 names a
// closure of another package's function inlined here by this package
// ("app.G.func1.F[...].2" for lib.F's). So a closure's own number and
// package are lost; the named function and its receiver, the file on the
// stack's next line and, in the steps probe, the site's line still tell
// paths apart. A function that isn't a closure keeps its whole name.
func normFunc(fn string) string {
	// A generic's type arguments may hold dots and slashes.
	var b strings.Builder
	depth := 0
	for _, r := range fn {
		switch {
		case r == '[':
			if depth == 0 {
				b.WriteString("[]") // "[...]" once the name is split at its dots
			}
			depth++
		case r == ']':
			depth--
		case depth == 0:
			b.WriteRune(r)
		}
	}
	fn = b.String()
	slash := strings.LastIndexByte(fn, '/') + 1
	dot := strings.IndexByte(fn[slash:], '.')
	if dot < 0 {
		return strings.ReplaceAll(fn, "[]", "[...]")
	}
	pkg, parts := fn[:slash+dot], strings.Split(fn[slash+dot+1:], ".")
	closure := false
	for len(parts) > 1 && isClosurePart(parts[len(parts)-1]) {
		parts, closure = parts[:len(parts)-1], true
	}
	name := parts[len(parts)-1]
	if n := len(parts); n >= 2 && strings.HasPrefix(parts[n-2], "(") {
		name = parts[n-2] + "." + name
	}
	if closure {
		return strings.ReplaceAll(name+".func", "[]", "[...]")
	}
	return strings.ReplaceAll(pkg+"."+name, "[]", "[...]")
}

// isClosurePart reports whether a dot-separated part of a function's
// name is a closure's ("func2", "2"), a go or defer wrapper's
// ("gowrap1", "deferwrap1") or empty ("glob..func1").
func isClosurePart(p string) bool {
	for _, pre := range []string{"func", "gowrap", "deferwrap"} {
		if rest, ok := strings.CutPrefix(p, pre); ok && rest != "" {
			p = rest
			break
		}
	}
	for _, r := range p {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// normFrame is normFunc for a stack's function line ("pkg.F.func1" or
// "created by pkg.F.func1 in goroutine N").
func normFrame(l string) string {
	pre, l := "", l
	if rest, ok := strings.CutPrefix(l, "created by "); ok {
		pre, l = "created by ", rest
	}
	post := ""
	if i := strings.Index(l, " in goroutine "); i >= 0 {
		l, post = l[:i], l[i:]
	}
	return pre + normFunc(l) + post
}

// compare reports the first line where got differs from main's.
func compare(t *testing.T, name, mode, want, got string) {
	t.Helper()
	if got == want {
		return
	}
	wl, gl := strings.Split(want, "\n"), strings.Split(got, "\n")
	for i := 0; i < max(len(wl), len(gl)); i++ {
		var w, g string
		if i < len(wl) {
			w = wl[i]
		}
		if i < len(gl) {
			g = gl[i]
		}
		if w != g {
			t.Errorf("%s probe, %s: differs from main's (testdata/%s.golden) at line %d:\nmain: %q\nhere: %q\nwhole output:\n%s", name, mode, name, i+1, w, g, got)
			return
		}
	}
}
