// Package racereport reads the race detector's reports (the text a -race
// binary writes to GORACE's log_path) and decides, for race detection
// (dsttest's Options.Race; DESIGN-RACE §4.8), which are the program's
// races and which are the simulation's own business.
//
// The format is the race runtime's (ThreadSanitizer's Go reports). It is
// not a stable interface, so the parser is pinned by tests on recorded
// reports and on a live one, and a block it can't read is kept
// (Report.Err), never guessed at.
//
// Whose code made an access is read from its stack by position: the
// first marker frame (internal/devmark) below the access, scanning from
// the top, says whether it is device code. One exception reads names: an
// access made inside a method of one of the run's device types
// (Rules.DeviceTypes: each device's type and the types it wraps) is
// device code too, so a device's own capability the program reaches
// through dst.As, which no marker wraps, is judged as the device's. Other
// code in a device's package (a function, another type's method) stays
// the program's. A built-in
// device (device/simdisk, device/simnet) and a user-written one are judged
// the same; device/ is not "the kit" here.
//
// The rules, in order (Classify):
//  1. Both accesses are device code: dropped (device internals,
//     serialized by the baton).
//  2. Two different goroutines both created by the scheduler's Run (two
//     runs' loops, truly concurrent in one process): kept.
//  3. Exactly one access on a goroutine beside the baton (the stall
//     watcher, the profile sampler) and the other under it: kept.
//  4. For each access that isn't device code: on a kit goroutine (one
//     the scheduler made, not a task), or whose first frame outside the
//     standard library is the kit's, dropped; both accesses in test files
//     (the harness's own code), dropped. A device-code access never makes
//     this rule drop.
//  5. Otherwise kept: the program's race.
//
// Verified:
//   - [race-std-by-module] A frame is the standard library's only when
//     its package is in no module the binary's build information names,
//     its path has no dot, and its file is under the standard library's
//     source directory (as this binary names it), or, its file trimmed
//     (-trimpath) or that directory unknown, its first element is the
//     standard library's: a module named without a dot is the program's,
//     its races kept, whether the build information names every module,
//     only a test binary's main module, or none, and with full file paths
//     also when its first element is one of std's ("go/...",
//     "internal/...").
//   - [race-adapter-frames] The kit's integration adapters
//     (integration/..., such as dsthttp and dstgrpc) stand where net/http
//     and grpc stand in the real program: their frames are passed over
//     like the standard library's when looking for an access's owner, so
//     the program's frame below decides, and a race between the program
//     and an adapter's own code (a handler's late write to its
//     ResponseWriter) is kept as Go keeps it, its adapter side named by
//     its first adapter frame when no frame of the program's is below.
//   - [race-filter-device-pair] A report whose two accesses are both
//     device code is dropped by rule 1, whatever frames sit above the
//     markers (the device's own, the kit's, a dst primitive's, the
//     program's callback run inside a device timer); its near twin with
//     one side's marker a devmark.Prog (the program called back) is not.
//   - [race-filter-two-runs] A report whose accesses are by two different
//     goroutines both created by the scheduler's Run is kept by rule 2,
//     though both are kit code; the same goroutine twice, or one of them
//     created elsewhere, is left to the later rules.
//   - [race-filter-beside] A report with exactly one access on a goroutine
//     beside the baton (created by the scheduler's loop, or by the
//     profile sampler's registration) and the other on one under it is
//     kept by rule 3; both beside, or neither, is left to the later rules.
//   - [race-filter-kit] Rule 4 drops a report one of whose non-device
//     accesses is on a kit goroutine or has the kit's first frame, or
//     whose two accesses are both in test files; the near twins (the
//     access in a program's file, on a task's goroutine; one access in a
//     non-test file) are kept, and a device-code access with the kit's
//     frames above its marker doesn't make it drop.
//   - [race-filter-keeps] A report no rule drops is kept by rule 5, its
//     device-code side placed at the program's call (the first frame
//     below the marker that is neither the kit's nor the standard
//     library's) and named by its own first frame outside the standard
//     library; a buffer hand-off (the World layer's range annotation,
//     recorded on the caller as a syscall's is) is placed at the
//     program's call; a report the parser can't read is kept.
//   - [race-filter-lost-stack] A report one of whose stacks the race
//     detector couldn't restore is dropped only when its restored access
//     alone decides it (rule 4 on that access); otherwise it is kept,
//     marked Lost, so the verdict can say so.
//   - [race-filter-generic] A report's verdict is the same whichever
//     device made its device-code side: the same report with a built-in
//     device's frames (device/simdisk, device/simnet) or a user-written
//     device's (another module's package) above the markers gets the same
//     class, rule and placement.
//   - [race-device-package] An access with no device marker whose first
//     frame outside the standard library and the kit is in a device
//     type's package, and is, or is called (through frames of the
//     device types' packages only) by, a method of one of
//     Rules.DeviceTypes (a device's capability the program called
//     through dst.As, a helper it calls), is device code: named by that
//     first frame, placed at the first frame below the method outside the
//     standard library, the kit and the device types' methods; with a
//     marker of the program's (devmark.Prog) above it, the same. Code in
//     a device's package that no device method called (a function of the
//     program's beside the device) is the program's, as is a device
//     method's frame lower in the stack below a program frame (a device
//     calling the program back); with DeviceTypes empty, every such
//     access is the program's.
//   - [race-report-parses] The parser reads this Go's reports field by
//     field (each access's operation, goroutine and frames; each
//     goroutine's state and creation stack; a lost stack): a live report
//     written by this test binary's race detector, and recorded ones.
package racereport

import (
	"errors"
	"path/filepath"
	"reflect"
	"runtime"
	"runtime/debug"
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

// String is "func file:line".
func (f Frame) String() string {
	if f.Func == "" {
		return "?"
	}
	return f.Func + " " + f.File + ":" + strconv.Itoa(f.Line)
}

// Short is "func (file.go:line)", the file without its directory.
func (f Frame) Short() string {
	if f.Func == "" {
		return "?"
	}
	return f.Func + " (" + filepath.Base(f.File) + ":" + strconv.Itoa(f.Line) + ")"
}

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

// goroot is the standard library's source directory as this binary's
// own frames name it ("/usr/local/go/src/"), read from a standard
// library function's file, so it is where the race detector's reports
// say std's files are even when the toolchain has moved or GOROOT is
// unset; "" when the binary was built with -trimpath (its std files
// are "strings/strings.go").
var goroot = func() string {
	f := runtime.FuncForPC(reflect.ValueOf(strings.Cut).Pointer())
	if f == nil {
		return ""
	}
	file, _ := f.FileLine(f.Entry())
	file = filepath.ToSlash(file)
	dir, ok := strings.CutSuffix(file, "strings/strings.go")
	if !ok || !absPath(file) {
		return ""
	}
	return dir
}()

// absPath reports whether a frame's file is a full path (not trimmed by
// -trimpath: "app/a.go", nor "<autogenerated>").
func absPath(file string) bool {
	return strings.HasPrefix(file, "/") || len(file) > 2 && file[1] == ':' && (file[2] == '/' || file[2] == '\\')
}

// modules are the modules this binary's build information names (the
// main module and the dependencies it records), for Std. It may be
// partial: a test binary records only its main module, and a
// workspace's other modules aren't dependencies.
var modules = buildModules()

func buildModules() []string {
	bi, ok := debug.ReadBuildInfo()
	if !ok || bi.Main.Path == "" {
		return nil
	}
	out := []string{bi.Main.Path}
	for _, d := range bi.Deps {
		out = append(out, d.Path)
	}
	return out
}

// stdRoots are the standard library's top-level package path elements
// (Go 1.27's $GOROOT/src, plus "main" never; "vendor" for its vendored
// packages, "cmd" for the toolchain's).
var stdRoots = map[string]bool{
	"archive": true, "arena": true, "bufio": true, "builtin": true, "bytes": true, "cmd": true, "cmp": true,
	"compress": true, "container": true, "context": true, "crypto": true, "database": true, "debug": true,
	"embed": true, "encoding": true, "errors": true, "expvar": true, "flag": true, "fmt": true, "go": true,
	"hash": true, "html": true, "image": true, "index": true, "internal": true, "io": true, "iter": true,
	"log": true, "maps": true, "math": true, "mime": true, "net": true, "os": true, "path": true,
	"plugin": true, "reflect": true, "regexp": true, "runtime": true, "simd": true, "slices": true,
	"sort": true, "strconv": true, "strings": true, "structs": true, "sync": true, "syscall": true,
	"testing": true, "text": true, "time": true, "unicode": true, "unique": true, "unsafe": true,
	"uuid": true, "vendor": true, "weak": true,
}

// Std reports whether f is the standard library's or the runtime's
// (REVIEW-B F5, R2-4), whatever a module is named (without a dot: "app",
// or "go/tools" and "internal/x", whose first element is one of std's)
// and wherever its files are (-trimpath, Bazel's relative paths):
//
//   - a package of a module the binary's build information names isn't;
//   - nor one whose path's first element has a dot (only the standard
//     library's paths have none);
//   - a dotless path with a full file path is the standard library's
//     when the file is under std's source directory (goroot), and not
//     otherwise;
//   - with the file trimmed (-trimpath, "<autogenerated>") or no goroot
//     known, the names decide: the standard library's when its first
//     element is one of std's (stdRoots); else it is a module named
//     without a dot ("main" and "command-line-arguments" included).
func (f Frame) Std() bool {
	pkg := f.Pkg()
	for _, m := range modules {
		if pkg == m || strings.HasPrefix(pkg, m+"/") {
			return false
		}
	}
	first, _, _ := strings.Cut(pkg, "/")
	if strings.Contains(first, ".") {
		return false
	}
	if file := filepath.ToSlash(f.File); goroot != "" && absPath(file) {
		return strings.HasPrefix(file, goroot)
	}
	return stdRoots[first]
}

// Access is one side of a race: what it did ("Write", "Previous read",
// "Atomic write", ...), by which goroutine (the race detector's number,
// not the Go goroutine id; Main for the main goroutine), and its stack,
// top first. Lost: the detector couldn't restore the stack (its history
// of the goroutine's accesses was overwritten; GORACE's history_size).
type Access struct {
	Op        string
	Addr      string
	Goroutine int
	Main      bool
	Frames    []Frame
	Lost      bool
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

// lostLine is the line the race detector writes for a stack it couldn't
// restore.
const lostLine = "[failed to restore the stack]"

func parseBlock(block string) Report {
	r := Report{Text: block, Goroutines: map[int]Goroutine{}}
	lines := strings.Split(block, "\n")
	n := 0 // accesses read
	var frames *[]Frame
	var lost *bool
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
			frames, lost = &a.Frames, &a.Lost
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
			i = readFrames(lines, i, frames, lost) - 1
			frames = nil
			continue
		}
	}
	if n != 2 {
		r.Err = errors.New("racereport: " + strconv.Itoa(n) + " accesses in a report, want 2")
		return r
	}
	for k, a := range r.Accesses {
		if len(a.Frames) == 0 && !a.Lost {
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
func readFrames(lines []string, i int, out *[]Frame, lost *bool) int {
	for i < len(lines) {
		l := lines[i]
		if strings.TrimSpace(l) == lostLine {
			if lost != nil {
				*lost = true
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

// Rules are what the filter needs to know of the binary it reads: the
// kit's module path, and the kit module's subtrees that hold programs and
// devices rather than the kit.
type Rules struct {
	// Kit is the kit's module path ("github.com/prince776/go-dst-kit").
	Kit string
	// User are the kit module's subtrees, relative to Kit, whose code is
	// a program's or a device's, not the kit's ("device", "examples").
	User []string
	// DeviceTypes are the run's device types, each "package/path.Name"
	// (no pointer, no type arguments): its disks', its network's and its
	// named devices', and the types each wraps (its Unwrap chain, its
	// embedded fields). Their methods are device code
	// ([race-device-package]).
	DeviceTypes []string
}

// devicePkg reports whether f is in the package of one of ru.DeviceTypes.
func (ru Rules) devicePkg(f Frame) bool {
	if len(ru.DeviceTypes) == 0 {
		return false
	}
	pkg := f.Pkg()
	for _, d := range ru.DeviceTypes {
		if i := strings.LastIndexByte(d, '.'); i > 0 && pkg == d[:i] {
			return true
		}
	}
	return false
}

// deviceMethod reports whether f is a method of one of ru.DeviceTypes, a
// closure in one or its method value's wrapper ("pkg.(*T).M",
// "pkg.T.M.func1", "pkg.(*T[...]).M-fm").
func (ru Rules) deviceMethod(f Frame) bool {
	for _, d := range ru.DeviceTypes {
		i := strings.LastIndexByte(d, '.')
		if i <= 0 {
			continue
		}
		rest, ok := strings.CutPrefix(f.Func, d[:i]+".")
		if !ok {
			continue
		}
		rest = strings.TrimPrefix(rest, "(*")
		rest, ok = strings.CutPrefix(rest, d[i+1:])
		if ok && rest != "" && strings.ContainsRune(".)[", rune(rest[0])) {
			return true
		}
	}
	return false
}

// KitRules are the rules for a binary built with this kit: its module
// path (this package's, less /internal/racereport), and the kit module's
// subtrees that hold devices and programs, not the kit: the built-in
// devices (judged as a user's), the examples, the site's snippets, and
// the race corpus's programs and user-style devices.
func KitRules() Rules {
	return Rules{Kit: strings.TrimSuffix(reflect.TypeOf(Rules{}).PkgPath(), "/internal/racereport"), User: []string{"device", "examples", "site", "internal/racecorpus"}}
}

// Class is why a report was kept or dropped.
type Class string

// The classes, by rule.
const (
	Unreadable   Class = "unreadable"    // kept: the parser couldn't read the report
	DevicePair   Class = "device"        // rule 1, dropped: both accesses device code
	TwoRuns      Class = "two-runs"      // rule 2, kept: two runs' loops
	Beside       Class = "beside-baton"  // rule 3, kept: one goroutine beside the baton, one under it
	KitGoroutine Class = "kit-goroutine" // rule 4, dropped: an access on one of the scheduler's goroutines
	KitCode      Class = "kit-code"      // rule 4, dropped: an access's first frame outside std is the kit's
	Harness      Class = "harness"       // rule 4, dropped: both accesses in test files
	Program      Class = "program"       // rule 5, kept
)

// Side is one access, as the filter read it.
type Side struct {
	// Device: device code (the first marker below the access is
	// devmark.Call or devmark.Go).
	Device bool
	// Top is the access's first frame outside the standard library (a
	// hand-off's: the program's call; device code's: the first above its
	// marker that is not the kit's either, the device's own), the zero
	// Frame if none.
	Top Frame
	// Call is, for device code, where the device was called from: the
	// first frame below the marker that is neither the kit's nor the
	// standard library's (the program's call into the World), the zero
	// Frame for a device goroutine or a call the kit made.
	Call Frame
	// Owner is "device", "program", "kit", "harness" (the program's code
	// in a test file), or "lost" (the stack wasn't restored).
	Owner string
}

// Verdict is a report's classification.
type Verdict struct {
	Keep  bool
	Rule  int // 1-5; 0 for an unreadable report
	Class Class
	Why   string
	Sides [2]Side
	// Lost: one access's stack wasn't restored, so the verdict was made
	// without it (a kept report is kept for want of it).
	Lost bool
}

// The marker frames (internal/devmark), relative to the kit's module.
const (
	markCall = "/internal/devmark.Call"
	markGo   = "/internal/devmark.Go"
	markProg = "/internal/devmark.Prog"
)

// marker returns the index of a's first marker frame from the top, and
// whether it is a device's (Call, Go) rather than the program's (Prog);
// -1, false with none.
func (ru Rules) marker(a Access) (int, bool) {
	for i, f := range a.Frames {
		fn, ok := strings.CutPrefix(f.Func, ru.Kit)
		if !ok {
			continue
		}
		switch fn {
		case markCall, markGo:
			return i, true
		case markProg:
			return i, false
		}
	}
	return -1, false
}

// DeviceCode reports whether a was made by device code (a marker, or a
// device's package: [race-device-package]).
func (ru Rules) DeviceCode(a Access) bool { return ru.place(a).Device }

// KitFrame reports whether f is the kit's own code: the kit module's, but not
// its User subtrees', nor test code (a file named *_test.go, a package
// named *_test).
func (ru Rules) KitFrame(f Frame) bool {
	pkg := f.Pkg()
	if ru.Kit == "" || pkg != ru.Kit && !strings.HasPrefix(pkg, ru.Kit+"/") {
		return false
	}
	for _, u := range ru.User {
		if p := ru.Kit + "/" + u; pkg == p || strings.HasPrefix(pkg, p+"/") {
			return false
		}
	}
	return !strings.HasSuffix(pkg, "_test") && !strings.HasSuffix(f.File, "_test.go")
}

// Adapter reports whether f is one of the kit's integration adapters'
// (integration/...: dsthttp, dstgrpc, x), which a program uses where it
// would use net/http or grpc: placed like the standard library
// ([race-adapter-frames]).
func (ru Rules) Adapter(f Frame) bool {
	return ru.Kit != "" && strings.HasPrefix(f.Pkg(), ru.Kit+"/integration/")
}

// HandOff reports whether f, an access's top frame, is an explicit range
// annotation (runtime.RaceReadRange or RaceWriteRange: the ABI wrapper
// the runtime reports for them, "runtime.racereadrange <autogenerated>"):
// a hand-off of a buffer, the World layer's or a syscall's, recorded on
// the caller's goroutine.
func HandOff(f Frame) bool {
	return (f.Func == "runtime.racereadrange" || f.Func == "runtime.racewriterange") && f.File == "<autogenerated>"
}

// place reads one access: device code or not, its top frame, its call
// site, its owner.
func (ru Rules) place(a Access) Side {
	if a.Lost && len(a.Frames) == 0 {
		return Side{Owner: "lost"}
	}
	i, dev := ru.marker(a)
	if dev {
		// Named by the device's own frame: the first above the marker
		// that is neither the standard library's nor the kit's (a kit
		// helper the device called, sim.Env's, is not its name); else the
		// first outside the standard library.
		s := Side{Device: true, Owner: "device"}
		for _, f := range a.Frames[:i] {
			if !f.Std() && !HandOff(f) && !ru.KitFrame(f) {
				s.Top = f
				break
			}
		}
		if s.Top.Func == "" {
			for _, f := range a.Frames[:i] {
				if !f.Std() && !HandOff(f) {
					s.Top = f
					break
				}
			}
		}
		for _, f := range a.Frames[i+1:] {
			if !f.Std() && !ru.KitFrame(f) {
				s.Call = f
				break
			}
		}
		return s
	}
	// A device's capability reached without a marker (dst.As): its first
	// frame outside std and the kit is in a device type's package, and a
	// device type's method is it or calls it from that package.
	top := len(a.Frames)
	if i >= 0 {
		top = i
	}
	if s, ok := ru.capability(a.Frames[:top]); ok {
		return s
	}
	handoff := len(a.Frames) > 0 && HandOff(a.Frames[0])
	adapter := false
	var firstAdapter Frame
	for _, f := range a.Frames {
		if ru.Adapter(f) {
			if !adapter {
				firstAdapter = f
			}
			adapter = true
			continue // an adapter stands where net/http stands: the frame below decides
		}
		if f.Std() || HandOff(f) {
			continue
		}
		if (handoff || adapter) && ru.KitFrame(f) {
			continue // the World layer that recorded the program's buffer, or an adapter's goroutine's start: the program's call is below
		}
		switch {
		case ru.KitFrame(f):
			return Side{Top: f, Owner: "kit"}
		case strings.HasSuffix(f.File, "_test.go"):
			return Side{Top: f, Owner: "harness"}
		}
		return Side{Top: f, Owner: "program"}
	}
	// No frame outside the standard library (a hand-off whose caller has
	// no instrumented access of its own shows none) or the adapters' (an
	// adapter's own goroutine, net/http's in the real program):
	// unattributed, so it can't be dropped as the kit's; named by its first
	// adapter frame if it has one (R2-2), else nothing.
	return Side{Owner: "program", Top: firstAdapter}
}

// capability reads frames (an access's, above any marker) for a device's
// capability: the first frame outside std and the kit (adapters passed
// over) is in a device type's package, and it or a frame below it, before
// the first frame outside std, the kit and those packages, is a device
// type's method. The side is named by the first frame, placed at the
// first frame below the method that is neither std's, the kit's nor a
// device method's.
func (ru Rules) capability(frames []Frame) (Side, bool) {
	first := -1
	for k, f := range frames {
		if f.Std() || HandOff(f) || ru.KitFrame(f) || ru.Adapter(f) {
			continue
		}
		if first < 0 {
			if !ru.devicePkg(f) {
				return Side{}, false
			}
			first = k
		}
		if !ru.devicePkg(f) {
			return Side{}, false // left the device's packages without a method
		}
		if !ru.deviceMethod(f) {
			continue
		}
		s := Side{Device: true, Owner: "device", Top: frames[first]}
		for _, g := range frames[k+1:] {
			if !g.Std() && !ru.KitFrame(g) && !ru.deviceMethod(g) {
				s.Call = g
				break
			}
		}
		return s, true
	}
	return Side{}, false
}

// kitGoroutine reports whether g is one of the scheduler's own goroutines
// (its loop, the stall watcher, the sampler, a device timer's fire
// goroutine): created by the kit's code, but not by the scheduler's
// spawn of a task (whose goroutines run the program and its devices).
func (ru Rules) kitGoroutine(g Goroutine) bool {
	for _, f := range g.Created {
		if f.Std() {
			continue
		}
		return ru.KitFrame(f) && f.Func != ru.Kit+"/internal/sched.(*Scheduler).spawn"
	}
	return false
}

// createdBy is the function whose go statement made goroutine g (its
// creation stack's top), "" if unknown or the main goroutine.
func createdBy(r Report, a Access) string {
	if a.Main {
		return ""
	}
	if g := r.Goroutines[a.Goroutine]; len(g.Created) > 0 {
		return g.Created[0].Func
	}
	return ""
}

// twoRuns: both accesses are by goroutines Run made (two runs' loops),
// different ones.
func (ru Rules) twoRuns(r Report) bool {
	run := ru.Kit + "/internal/sched.(*Scheduler).Run"
	return createdBy(r, r.Accesses[0]) == run && createdBy(r, r.Accesses[1]) == run &&
		r.Accesses[0].Goroutine != r.Accesses[1].Goroutine
}

// besideOne: exactly one access is on a goroutine beside the baton (made
// by the scheduler's loop: the stall watcher; or by the sampler's
// registration).
func (ru Rules) besideOne(r Report) bool {
	n := 0
	for _, a := range r.Accesses {
		switch createdBy(r, a) {
		case ru.Kit + "/internal/sched.(*Scheduler).loop", ru.Kit + "/internal/sched.samplerRegister":
			n++
		}
	}
	return n == 1
}

// Classify applies the rules in order (the package comment) to r.
func (ru Rules) Classify(r Report) Verdict {
	if r.Err != nil {
		return Verdict{Keep: true, Class: Unreadable, Why: r.Err.Error()}
	}
	var v Verdict
	for k, a := range r.Accesses {
		v.Sides[k] = ru.place(a)
		if v.Sides[k].Owner == "lost" {
			v.Lost = true
		}
	}
	s0, s1 := v.Sides[0], v.Sides[1]
	// Rule 1.
	if s0.Device && s1.Device {
		v.Rule, v.Class, v.Why = 1, DevicePair, "both accesses are device code"
		return v
	}
	// Rule 2.
	if ru.twoRuns(r) {
		v.Keep, v.Rule, v.Class, v.Why = true, 2, TwoRuns, "two runs' loops (two goroutines created by the scheduler's Run)"
		return v
	}
	// Rule 3.
	if ru.besideOne(r) {
		v.Keep, v.Rule, v.Class, v.Why = true, 3, Beside, "one goroutine beside the baton (the stall watcher or the sampler), one under it"
		return v
	}
	// Rule 4: the sides that aren't device code. A lost side is neither
	// known to be device code nor known not to be: only the restored side
	// decides.
	for k, a := range r.Accesses {
		s := v.Sides[k]
		if s.Device || s.Owner == "lost" {
			continue
		}
		if !a.Main && ru.kitGoroutine(r.Goroutines[a.Goroutine]) {
			v.Rule, v.Class, v.Why = 4, KitGoroutine, "access "+strconv.Itoa(k)+" is on the scheduler's goroutine created at "+r.Goroutines[a.Goroutine].Created[0].Short()
			return v
		}
		if s.Owner == "kit" {
			v.Rule, v.Class, v.Why = 4, KitCode, "access "+strconv.Itoa(k)+"'s first frame outside the standard library is the kit's: "+s.Top.Short()
			return v
		}
	}
	if s0.Owner == "harness" && s1.Owner == "harness" {
		v.Rule, v.Class, v.Why = 4, Harness, "both accesses are in test files (the harness's own code)"
		return v
	}
	// Rule 5.
	v.Keep, v.Rule, v.Class, v.Why = true, 5, Program, "the program's race"
	if v.Lost {
		v.Why = "kept: one access's stack was lost, so whose code made it is unknown"
	}
	return v
}
