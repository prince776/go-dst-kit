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
	"errors"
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

// String is "func file:line" (no fmt: see dsttest's raceWatch, which
// classifies with the race detector's view of its sync hidden).
func (f Frame) String() string { return f.Func + " " + f.File + ":" + strconv.Itoa(f.Line) }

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

// The report is read without regexps or fmt: dsttest parses it with its
// sync hidden from the race detector (the sink), where anything kept in a
// sync.Pool (a regexp's machine, a printer) would be handed to a task with
// no edge, and with a worker parsing every report its seed made.

// accessLine is "[Previous ][atomic ]read|write at 0x.. by goroutine N:"
// (or "by main goroutine:").
func accessLine(l string) (op, addr string, g int, main, ok bool) {
	body, found := strings.CutSuffix(l, ":")
	if !found {
		return
	}
	op, rest, found := strings.Cut(body, " at 0x")
	if !found {
		return
	}
	o := strings.ToLower(op)
	o = strings.TrimPrefix(o, "previous ")
	o = strings.TrimPrefix(o, "atomic ")
	if o != "read" && o != "write" {
		return
	}
	hex, who, found := strings.Cut(rest, " by ")
	if !found || hex == "" || strings.Trim(hex, "0123456789abcdef") != "" {
		return
	}
	addr = "0x" + hex
	if who == "main goroutine" {
		return op, addr, 0, true, true
	}
	num, found := strings.CutPrefix(who, "goroutine ")
	if !found {
		return
	}
	g, err := strconv.Atoi(num)
	if err != nil {
		return
	}
	return op, addr, g, false, true
}

// goroutineLine is "Goroutine N (state) created at:".
func goroutineLine(l string) (id int, state string, ok bool) {
	body, found := strings.CutPrefix(l, "Goroutine ")
	if !found {
		return
	}
	body, found = strings.CutSuffix(body, ") created at:")
	if !found {
		return
	}
	num, state, found := strings.Cut(body, " (")
	if !found || state == "" || strings.Trim(state, "abcdefghijklmnopqrstuvwxyz") != "" {
		return
	}
	id, err := strconv.Atoi(num)
	return id, state, err == nil
}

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
		if op, addr, g, main, ok := accessLine(l); ok {
			if n == 2 {
				r.Err = errors.New("racereport: a third access in one report: " + strconv.Quote(l))
				return r
			}
			a := &r.Accesses[n]
			n++
			a.Op, a.Addr, a.Goroutine, a.Main = op, addr, g, main
			frames, unrestored = &a.Frames, &a.Unrestored
			continue
		}
		if id, state, ok := goroutineLine(l); ok {
			g := Goroutine{ID: id, State: state}
			i = readFrames(lines, i+1, &g.Created, nil) - 1
			r.Goroutines[id] = g
			frames = nil
			continue
		}
		if frames != nil && strings.HasPrefix(l, "  ") {
			i = readFrames(lines, i, frames, unrestored) - 1
			frames = nil
			continue
		}
	}
	if n != 2 {
		r.Err = errors.New("racereport: " + strconv.Itoa(n) + " accesses in a report, want 2")
		return r
	}
	for k, a := range r.Accesses {
		if len(a.Frames) == 0 && !a.Unrestored {
			r.Err = errors.New("racereport: access " + strconv.Itoa(k) + " (" + a.Op + ") has no frames")
			return r
		}
		if !a.Main {
			if _, ok := r.Goroutines[a.Goroutine]; !ok {
				r.Err = errors.New("racereport: goroutine " + strconv.Itoa(a.Goroutine) + " has no creation stack")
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
	// Marked is the race POC AW's rule for devices: whether an access is
	// a device's is read from its stack's marker frames (MarkedDevice),
	// not from the device's package, and Devices and DeviceTypes are
	// unused. A report whose two accesses are both device code is
	// dropped: device code runs under the baton, one goroutine at a time.
	// The built-in devices' packages are not the kit's here (they get
	// what a user's device gets).
	Marked bool
	// Beside (race POC AW-1, with Marked) keeps a kit-vs-kit report when
	// exactly one of its goroutines runs beside the baton (the stall
	// watcher, the profile sampler) and the other under it (the loop, a
	// task): those two are truly concurrent, so their race is the kit's
	// bug, not baton-serialized bookkeeping.
	Beside bool
	// Loops (race POC AW2-L, with Marked) keeps a report whose two
	// accesses are by two schedulers' loops (goroutines Run made): a run
	// has one loop, so they are two runs, truly concurrent in one process.
	Loops bool
	// StdShared (race POC AW2-c, measured): drop a report with exactly
	// one side device code when both accesses are made by the same
	// standard-library package's code (frame 0, not a hand-off's range):
	// std's process-wide state (a sync.Pool's objects: fmt's printers)
	// used by device code, whose sync is hidden, and by the program.
	StdShared bool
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
//
// A hand-off annotation (dst.DeviceReads, dst.DeviceWrote: a device's
// read or write of the program's buffer, recorded on the caller's
// goroutine, as syscall.Write and Read record theirs) is placed at the
// program's call: the first frame past it that is neither the kit's nor
// a device's (the race POC's boundary fix). With none, it is
// unattributed (kept).
func (ru Rules) Place(a Access) Side {
	handoff := false
	for i, f := range a.Frames {
		if i == 0 && HandOff(f) {
			handoff = true
			continue
		}
		pkg := f.Pkg()
		if Std(pkg) {
			continue
		}
		if !handoff && ru.Kit != "" && pkg == ru.Kit+"/dst" && (strings.HasSuffix(f.Func, ".DeviceReads") || strings.HasSuffix(f.Func, ".DeviceWrote")) {
			handoff = true
			continue
		}
		if handoff {
			if s := ru.Place(Access{Frames: []Frame{f}}); s.Owner == "kit" || s.Owner == "device" {
				continue
			}
			return Side{f, "program"}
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
	if handoff {
		// No program frame shows (a function with no instrumented access
		// of its own, a closure calling a Write, has no frame in the race
		// runtime's stack): unattributed, so kept, as any access that
		// can't be placed.
		return Side{Owner: "unattributed"}
	}
	return Side{Owner: "unattributed"}
}

// HandOff reports whether f, an access's top frame, is an explicit range
// annotation (runtime.RaceReadRange or RaceWriteRange: the ABI wrapper
// the runtime reports for them, "runtime.racereadrange <autogenerated>"):
// a hand-off of a buffer (dst.DeviceReads/DeviceWrote's, syscall's). The
// caller of the annotation doesn't show in the stack (the race runtime
// takes the wrapper's return address), so the wrapper marks it.
func HandOff(f Frame) bool {
	return (f.Func == "runtime.racereadrange" || f.Func == "runtime.racewriterange") && f.File == "<autogenerated>"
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
	return funcPkg(top) == ru.Kit+"/internal/sched" && !strings.HasSuffix(top, ".spawn") && !strings.HasSuffix(top, ".spawnSync")
}

// Verdict is a report's classification: Keep, the program's race; else
// Why it was dropped.
type Verdict struct {
	Keep  bool
	Why   string
	Sides [2]Side
}

// Classify (no fmt: see Frame.String) keeps a report only when both accesses' first frames outside
// the standard library are the program's (not the kit's, not a device's)
// and neither goroutine is the scheduler's own. A report that can't be
// read, or whose access can't be placed, is kept: nothing is dropped
// without the frame that shows whose it is.
func (ru Rules) Classify(r Report) Verdict {
	if r.Err != nil {
		return Verdict{Keep: true, Why: r.Err.Error()}
	}
	if ru.Marked {
		return ru.classifyMarked(r)
	}
	var v Verdict
	for k, a := range r.Accesses {
		v.Sides[k] = ru.Place(a)
		if !a.Main && ru.KitGoroutine(r.Goroutines[a.Goroutine]) {
			v.Why = "access " + strconv.Itoa(k) + " is by the scheduler's goroutine " + strconv.Itoa(a.Goroutine) + " (created at " + r.Goroutines[a.Goroutine].Created[0].String() + ")"
			return v
		}
	}
	for k, s := range v.Sides {
		if s.Owner == "kit" || s.Owner == "device" {
			v.Why = "access " + strconv.Itoa(k) + "'s first frame outside the standard library is the " + s.Owner + "'s: " + s.Frame.String()
			return v
		}
	}
	if !ru.KeepHarness && harness(v.Sides[0]) && harness(v.Sides[1]) {
		v.Why = "harness: both accesses are in test files (" + v.Sides[0].Frame.String() + " vs " + v.Sides[1].Frame.String() + ")"
		return v
	}
	v.Keep = true
	return v
}

// harness reports whether a program side is in a test file.
func harness(s Side) bool { return s.Owner == "program" && strings.HasSuffix(s.Frame.File, "_test.go") }

// The marker frames (internal/devmark): a device call, a device
// goroutine's body, and the program called back from inside a device call.
const (
	markDevCall = "/internal/devmark.Call"
	markDevGo   = "/internal/devmark.Go"
	markProg    = "/internal/devmark.Prog"
)

// MarkedDevice reports whether a was made by device code: the first
// marker frame in its stack, from the top, is a device call's or a device
// goroutine's (not the program's callback's). An access with no marker,
// or whose stack wasn't restored, is not.
func (ru Rules) MarkedDevice(a Access) bool {
	_, dev := ru.marker(a)
	return dev
}

// marker returns the index of a's first marker frame and whether it is a
// device's (-1, false: none).
func (ru Rules) marker(a Access) (int, bool) {
	for i, f := range a.Frames {
		if !strings.HasPrefix(f.Func, ru.Kit) {
			continue
		}
		fn := f.Func[len(ru.Kit):]
		switch fn {
		case markDevCall, markDevGo:
			return i, true
		case markProg:
			return i, false
		}
	}
	return -1, false
}

// CallSite is where a device-code access's device call was made: the
// first frame past the marker that is neither the kit's nor the
// standard library's (the program's call of the World's FS, file or
// conn), or the zero Frame (a device goroutine, a call the kit made).
func (ru Rules) CallSite(a Access) Frame {
	i, dev := ru.marker(a)
	if !dev {
		return Frame{}
	}
	mr := ru.markedRules()
	for _, f := range a.Frames[i+1:] {
		if Std(f.Pkg()) || mr.kit(f.Pkg(), f.File) {
			continue
		}
		return f
	}
	return Frame{}
}

func (ru Rules) markedRules() Rules {
	mr := ru
	mr.KitUser = append(append([]string(nil), ru.KitUser...), "device")
	mr.Devices, mr.DeviceTypes = nil, nil
	return mr
}

// classifyMarked is Classify under the Marked rule: dropped when both
// accesses are device code; else A's rules for the program's side(s) (a
// kit goroutine, a kit frame, two test-file accesses); kept otherwise. A
// device-code access is the device's whoever wrote the frames on top (a
// dst primitive the device calls, the kit's own mount table).
func (ru Rules) classifyMarked(r Report) Verdict {
	mr := ru.markedRules()
	var v Verdict
	var dev [2]bool
	for k, a := range r.Accesses {
		dev[k] = mr.MarkedDevice(a)
		if dev[k] {
			v.Sides[k] = Side{Frame: mr.CallSite(a), Owner: "device-call"}
		} else {
			v.Sides[k] = mr.Place(a)
		}
	}
	if dev[0] && dev[1] {
		v.Why = "both accesses are device code (marker frames): run under the baton, one goroutine at a time"
		return v
	}
	if ru.StdShared && dev[0] != dev[1] && sameStdTop(r) {
		v.Why = "std's shared state: both accesses by " + r.Accesses[0].Frames[0].Pkg() + ", one side device code"
		return v
	}
	if ru.Loops && mr.twoLoops(r) {
		v.Keep = true
		v.Why = "kit: two runs' loops"
		return v
	}
	if ru.Beside && mr.besideOne(r) {
		v.Keep = true
		v.Why = "kit: one goroutine beside the baton, one under it"
		return v
	}
	for k, a := range r.Accesses {
		if dev[k] {
			// race POC AW3 (REVIEW-AW2 F1): the kit-goroutine rule is only
			// for the sides that aren't device code (POC-AW2 §5.1 8.4): a
			// device timer runs on the loop, and its accesses are the
			// device's, judged against the program's other side.
			continue
		}
		if !a.Main && mr.KitGoroutine(r.Goroutines[a.Goroutine]) {
			v.Why = "access " + strconv.Itoa(k) + " is by the scheduler's goroutine " + strconv.Itoa(a.Goroutine) + " (created at " + r.Goroutines[a.Goroutine].Created[0].String() + ")"
			return v
		}
	}
	for k, s := range v.Sides {
		if !dev[k] && s.Owner == "kit" {
			v.Why = "access " + strconv.Itoa(k) + "'s first frame outside the standard library is the kit's: " + s.Frame.String()
			return v
		}
	}
	if !ru.KeepHarness && !dev[0] && !dev[1] && harness(v.Sides[0]) && harness(v.Sides[1]) {
		v.Why = "harness: both accesses are in test files (" + v.Sides[0].Frame.String() + " vs " + v.Sides[1].Frame.String() + ")"
		return v
	}
	v.Keep = true
	return v
}

// besideOne: exactly one of r's goroutines runs beside the baton (made
// by the scheduler's loop: the stall watcher; or by the sampler's
// registration), and the other doesn't.
func (ru Rules) besideOne(r Report) bool {
	n := 0
	for _, a := range r.Accesses {
		if a.Main {
			continue
		}
		g := r.Goroutines[a.Goroutine]
		if len(g.Created) == 0 {
			return false // can't tell
		}
		top := g.Created[0].Func
		if top == ru.Kit+"/internal/sched.(*Scheduler).loop" || top == ru.Kit+"/internal/sched.samplerRegister" {
			n++
		}
	}
	return n == 1
}

// twoLoops: both of r's accesses are by goroutines Run made (loops).
func (ru Rules) twoLoops(r Report) bool {
	for _, a := range r.Accesses {
		if a.Main {
			return false
		}
		g := r.Goroutines[a.Goroutine]
		if len(g.Created) == 0 || g.Created[0].Func != ru.Kit+"/internal/sched.(*Scheduler).Run" {
			return false
		}
	}
	return r.Accesses[0].Goroutine != r.Accesses[1].Goroutine
}

// sameStdTop: both accesses were made by code of one std package (the
// first frame past the runtime's), and neither is a hand-off's range.
func sameStdTop(r Report) bool {
	var pkg [2]string
	for k, a := range r.Accesses {
		if len(a.Frames) == 0 || HandOff(a.Frames[0]) {
			return false
		}
		for _, f := range a.Frames { // past the runtime's own (slicecopy, mapassign): the code that made the access
			if p := f.Pkg(); p != "runtime" {
				pkg[k] = p
				break
			}
		}
		if pkg[k] == "" || !Std(pkg[k]) {
			return false
		}
	}
	return pkg[0] == pkg[1]
}
