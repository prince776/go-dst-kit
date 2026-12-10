// Package racereport reads the race detector's reports (the text a -race
// binary writes to GORACE's log_path) and tells a program's race from the
// simulation's own (the race spike, Design A's filter).
//
// The format is the race runtime's (ThreadSanitizer's Go reports): it is
// not a stable interface, so the parser is pinned by tests on a recorded
// report and on a live one, and fails loudly (Report.Err) on a block it
// can't read rather than guessing.
package racereport

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Frame is one stack frame: the function as the report names it, and its
// file and line.
type Frame struct {
	Func string
	File string
	Line int
}

func (f Frame) String() string { return fmt.Sprintf("%s %s:%d", f.Func, f.File, f.Line) }

// Pkg is the frame's package path: the function's name up to its first
// '.' after the last '/' (type arguments, which may hold paths, ignored).
func (f Frame) Pkg() string { return funcPkg(f.Func) }

func funcPkg(fn string) string {
	// Drop bracketed type arguments ("(*Chan[go.shape.*a/b.T]).Send").
	var b strings.Builder
	depth := 0
	for _, r := range fn {
		switch {
		case r == '[':
			depth++
		case r == ']':
			depth--
		case depth == 0:
			b.WriteRune(r)
		}
	}
	s := b.String()
	slash := strings.LastIndexByte(s, '/')
	dot := strings.IndexByte(s[slash+1:], '.')
	if dot < 0 {
		return s
	}
	return s[:slash+1+dot]
}

// Std reports whether pkg is the standard library's or the runtime's: a
// path whose first element has no dot.
func Std(pkg string) bool {
	first, _, _ := strings.Cut(pkg, "/")
	return !strings.Contains(first, ".")
}

// Access is one side of a race: what it did ("Write", "Previous read",
// "Atomic write", ...), by which goroutine (the race detector's number,
// not the Go goroutine id; Main for the main goroutine), and its stack,
// top first. Unrestored: the detector could not restore the stack (its
// history was overwritten).
type Access struct {
	Op         string
	Addr       string
	Goroutine  int
	Main       bool
	Frames     []Frame
	Unrestored bool
}

// Write reports whether the access wrote.
func (a Access) Write() bool { return strings.Contains(strings.ToLower(a.Op), "write") }

// Goroutine is a goroutine a report names: its state then ("running",
// "finished") and where it was created, top first.
type Goroutine struct {
	ID      int
	State   string
	Created []Frame
}

// Report is one data race: the current access (Accesses[0], made by the
// goroutine that wrote the report) and the previous one.
type Report struct {
	Accesses   [2]Access
	Goroutines map[int]Goroutine
	Text       string
	// Err is set when the block couldn't be read: the format changed.
	Err error
}

const (
	sep    = "=================="
	header = "WARNING: DATA RACE"
)

var (
	accessRe    = regexp.MustCompile(`^((?:Previous )?(?:[Aa]tomic )?(?:[Rr]ead|[Ww]rite)) at (0x[0-9a-f]+) by (?:goroutine (\d+)|(main goroutine)):$`)
	goroutineRe = regexp.MustCompile(`^Goroutine (\d+) \(([a-z]+)\) created at:$`)
)

// The frame lines are most of a report: read without regexps (a sweep's
// worker parses every report the detector writes, kit noise included).

// funcLine is "  pkg.F()": the function's name.
func funcLine(l string) (string, bool) {
	if len(l) < 5 || l[0] != ' ' || l[1] != ' ' || l[2] == ' ' || l[2] == '\t' || !strings.HasSuffix(l, "()") {
		return "", false
	}
	return l[2 : len(l)-2], true
}

// fileLine is "      /path/file.go:123 +0x1c": the file and line.
func fileLine(l string) (string, int, bool) {
	t := strings.TrimLeft(l, " \t")
	if len(t) == len(l) || t == "" {
		return "", 0, false
	}
	if i := strings.LastIndex(t, " +0x"); i >= 0 {
		t = t[:i]
	}
	c := strings.LastIndexByte(t, ':')
	if c <= 0 {
		return "", 0, false
	}
	n, err := strconv.Atoi(t[c+1:])
	if err != nil {
		return "", 0, false
	}
	return t[:c], n, true
}

// Parse reads every data race report in log, in the order written.
func Parse(log string) []Report {
	var out []Report
	for _, block := range strings.Split(log, sep) {
		if !strings.Contains(block, header) {
			continue
		}
		out = append(out, parseBlock(strings.Trim(block, "\n")))
	}
	return out
}

func parseBlock(block string) Report {
	r := Report{Text: block, Goroutines: map[int]Goroutine{}}
	lines := strings.Split(block, "\n")
	n := 0 // accesses read
	var frames *[]Frame
	var unrestored *bool
	for i := 0; i < len(lines); i++ {
		l := lines[i]
		if !strings.HasPrefix(l, " ") && strings.HasSuffix(l, ":") && strings.Contains(l, " at 0x") {
			m := accessRe.FindStringSubmatch(l)
			if m == nil {
				continue
			}
			if n == 2 {
				r.Err = fmt.Errorf("racereport: a third access in one report: %q", l)
				return r
			}
			a := &r.Accesses[n]
			n++
			a.Op, a.Addr = m[1], m[2]
			if m[4] != "" {
				a.Main = true
			} else {
				a.Goroutine, _ = strconv.Atoi(m[3])
			}
			frames, unrestored = &a.Frames, &a.Unrestored
			continue
		}
		if strings.HasPrefix(l, "Goroutine ") {
			if m := goroutineRe.FindStringSubmatch(l); m != nil {
				id, _ := strconv.Atoi(m[1])
				g := Goroutine{ID: id, State: m[2]}
				i = readFrames(lines, i+1, &g.Created, nil) - 1
				r.Goroutines[id] = g
				frames = nil
				continue
			}
		}
		if frames != nil && strings.HasPrefix(l, "  ") {
			i = readFrames(lines, i, frames, unrestored) - 1
			frames = nil
			continue
		}
	}
	if n != 2 {
		r.Err = fmt.Errorf("racereport: %d accesses in a report, want 2", n)
		return r
	}
	for k, a := range r.Accesses {
		if len(a.Frames) == 0 && !a.Unrestored {
			r.Err = fmt.Errorf("racereport: access %d (%s) has no frames", k, a.Op)
			return r
		}
		if !a.Main {
			if _, ok := r.Goroutines[a.Goroutine]; !ok {
				r.Err = fmt.Errorf("racereport: goroutine %d has no creation stack", a.Goroutine)
				return r
			}
		}
	}
	return r
}

// readFrames reads "  func()\n      file:line +0x.." pairs from lines[i:]
// until a line that is neither, and returns where it stopped.
func readFrames(lines []string, i int, out *[]Frame, unrestored *bool) int {
	for i < len(lines) {
		l := lines[i]
		if strings.TrimSpace(l) == "[failed to restore the stack]" {
			if unrestored != nil {
				*unrestored = true
			}
			i++
			continue
		}
		fn, ok := funcLine(l)
		if !ok || i+1 >= len(lines) {
			return i
		}
		file, line, ok := fileLine(lines[i+1])
		if !ok {
			return i
		}
		*out = append(*out, Frame{Func: fn, File: file, Line: line})
		i += 2
	}
	return i
}

// Rules say what is the simulation's own code.
type Rules struct {
	// Kit is the kit's module path: its packages are the simulation's,
	// but for KitUser's subtrees and test code (a package named *_test,
	// a file named *_test.go).
	Kit string
	// KitUser are the kit module's subtrees that hold programs, not the
	// kit (the examples, the site's snippets).
	KitUser []string
	// Devices are the packages of the run's devices: infrastructure, as
	// a kernel is. DeviceTypes are the devices' own types ("pkg.Name"): a
	// method of one is the device's even in a test file (a device a test
	// defines, beside the test's own code, in its _test package).
	Devices     map[string]bool
	DeviceTypes map[string]bool
	// KeepHarness keeps a race between two test-file accesses (the test
	// harness's own code: a workload's counters, a check's maps). By
	// default it is dropped: harness code runs only inside a simulation,
	// where nothing else runs between two World operations, so it can't
	// race in practice (the kit's docs teach that style). A race with
	// either side in non-test code is always kept.
	KeepHarness bool
}

// receiver is the frame's method receiver type as "pkg.Name" ("" for a
// plain function): "pkg.(*T).M.func1" and "pkg.T.M" give "pkg.T".
func (f Frame) receiver() string {
	pkg := f.Pkg()
	rest := strings.TrimPrefix(f.Func, pkg+".")
	if rest == f.Func {
		return ""
	}
	if strings.HasPrefix(rest, "(*") {
		if i := strings.IndexByte(rest, ')'); i > 2 {
			name, _, _ := strings.Cut(rest[2:i], "[")
			return pkg + "." + name
		}
		return ""
	}
	name, after, ok := strings.Cut(rest, ".")
	if !ok || after == "" || strings.HasPrefix(name, "func") || name == "init" {
		return ""
	}
	name, _, _ = strings.Cut(name, "[")
	return pkg + "." + name
}

// Side is one access's place: the first frame outside the standard
// library, and whose code that is.
type Side struct {
	Frame Frame
	Owner string // "program", "kit", "device", or "unattributed"
}

// Place finds an access's first frame outside the standard library and
// the runtime, and whose code it is.
func (ru Rules) Place(a Access) Side {
	for _, f := range a.Frames {
		pkg := f.Pkg()
		if Std(pkg) {
			continue
		}
		switch {
		case ru.DeviceTypes[f.receiver()]:
			return Side{f, "device"}
		case strings.HasSuffix(f.File, "_test.go"):
			return Side{f, "program"} // a test's own code, even in a device's or the kit's package
		case ru.Devices[pkg]:
			return Side{f, "device"}
		case ru.kit(pkg, f.File):
			return Side{f, "kit"}
		}
		return Side{f, "program"}
	}
	return Side{Owner: "unattributed"}
}

func (ru Rules) kit(pkg, file string) bool {
	if ru.Kit == "" || pkg != ru.Kit && !strings.HasPrefix(pkg, ru.Kit+"/") {
		return false
	}
	for _, u := range ru.KitUser {
		if p := ru.Kit + "/" + u; pkg == p || strings.HasPrefix(pkg, p+"/") {
			return false
		}
	}
	return !strings.HasSuffix(pkg, "_test") && !strings.HasSuffix(file, "_test.go")
}

// KitGoroutine reports whether g is one of the scheduler's own goroutines
// (the loop, which runs Always checks, progress and state functions; the
// stall watcher; the sampler): created by the scheduler's package, but not
// by its spawn of a task.
func (ru Rules) KitGoroutine(g Goroutine) bool {
	if len(g.Created) == 0 {
		return false
	}
	top := g.Created[0].Func
	return funcPkg(top) == ru.Kit+"/internal/sched" && !strings.HasSuffix(top, ".spawnSync")
}

// Verdict is a report's classification: Keep, the program's race; else
// Why it was dropped.
type Verdict struct {
	Keep  bool
	Why   string
	Sides [2]Side
}

// Classify keeps a report only when both accesses' first frames outside
// the standard library are the program's (not the kit's, not a device's)
// and neither goroutine is the scheduler's own. A report that can't be
// read, or whose access can't be placed, is kept: nothing is dropped
// without the frame that shows whose it is.
func (ru Rules) Classify(r Report) Verdict {
	if r.Err != nil {
		return Verdict{Keep: true, Why: r.Err.Error()}
	}
	var v Verdict
	for k, a := range r.Accesses {
		v.Sides[k] = ru.Place(a)
		if !a.Main && ru.KitGoroutine(r.Goroutines[a.Goroutine]) {
			v.Why = fmt.Sprintf("access %d is by the scheduler's goroutine %d (created at %s)", k, a.Goroutine, r.Goroutines[a.Goroutine].Created[0])
			return v
		}
	}
	for k, s := range v.Sides {
		if s.Owner == "kit" || s.Owner == "device" {
			v.Why = fmt.Sprintf("access %d's first frame outside the standard library is the %s's: %s", k, s.Owner, s.Frame)
			return v
		}
	}
	if !ru.KeepHarness && harness(v.Sides[0]) && harness(v.Sides[1]) {
		v.Why = fmt.Sprintf("harness: both accesses are in test files (%s vs %s)", v.Sides[0].Frame, v.Sides[1].Frame)
		return v
	}
	v.Keep = true
	return v
}

// harness reports whether a program side is in a test file.
func harness(s Side) bool { return s.Owner == "program" && strings.HasSuffix(s.Frame.File, "_test.go") }
