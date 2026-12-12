package resourcetrack

import (
	"fmt"
	"runtime"
	"slices"
	"strconv"
	"strings"
)

// The detectors' findings and their text. A finding names a handle by
// what the user asked for and where it was opened, never by an ID, an
// address or a registration order: the same seed gives the same report,
// byte for byte, in any process that runs it ([leaks-deterministic]).

// Finding is one kind of leaked handle: the handles of one kind, name,
// host, incarnation and open site are one finding with a count (a loop
// that leaks a file per iteration is one line, not a thousand).
type Finding struct {
	Kind  string
	Name  string
	Host  string
	Inc   int
	Site  string // the open site, "fn (file.go:line)"; "" when no frame outside the kit
	Code  int    // the exit code (the exit findings; zero for the unreachable ones)
	Count int
}

// Unreachable are the findings for the open entries whose handle is no
// longer reachable: dropped while open, so nobody can ever close them.
// Call it after the run's garbage collections ([leak-unreachable-while-
// open]); the entries' Alive closures read the weak pointers.
func Unreachable(open []*Entry) []Finding {
	var es []*Entry
	for _, e := range open {
		if e.Leaked || !e.Alive() { // Leaked: judged unreachable at its incarnation's end
			es = append(es, e)
		}
	}
	return group(es)
}

// OpenAtExit are the findings for the entries a clean end left open
// (Code 0): reachable or not, a handle still open when its process
// exited by w.Exit(0) or a termination that drained.
func OpenAtExit(exited []*Entry) []Finding {
	var es []*Entry
	for _, e := range exited {
		if e.Code == 0 && !e.Leaked { // a leaked one is reported as a leak already
			es = append(es, e)
		}
	}
	return group(es)
}

// group symbolizes the entries' open sites and merges equals, sorted by
// a stable key: site, name, kind, host, incarnation, code.
func group(es []*Entry) []Finding {
	var out []Finding
	for _, e := range es {
		f := Finding{Kind: e.Kind, Name: e.Name, Host: e.Host, Inc: e.Inc, Site: e.Site(), Code: e.Code, Count: 1}
		i := slices.IndexFunc(out, func(g Finding) bool { return g.key() == f.key() })
		if i >= 0 {
			out[i].Count++
			continue
		}
		out = append(out, f)
	}
	slices.SortFunc(out, func(a, b Finding) int {
		if c := strings.Compare(a.Site, b.Site); c != 0 {
			return c
		}
		if c := strings.Compare(a.Name, b.Name); c != 0 {
			return c
		}
		if c := strings.Compare(a.Kind, b.Kind); c != 0 {
			return c
		}
		if c := strings.Compare(a.Host, b.Host); c != 0 {
			return c
		}
		if a.Inc != b.Inc {
			return a.Inc - b.Inc
		}
		return a.Code - b.Code
	})
	return out
}

func (f Finding) key() string {
	return strings.Join([]string{f.Kind, f.Name, f.Host, strconv.Itoa(f.Inc), f.Site, strconv.Itoa(f.Code)}, "\x00")
}

// total is the handles the findings count.
func total(fs []Finding) int {
	n := 0
	for _, f := range fs {
		n += f.Count
	}
	return n
}

// Report is the text for a run's findings, "" when there are none. The
// first line is the failure's signature line (Signature keeps a line's
// shape, not its numbers): the count, and the first finding's kind and
// open function -- no path, no line, nothing that varies between
// builds. capNote, when not "", closes the report.
func Report(unreachable, atExit []Finding, capNote string) string {
	if len(unreachable) == 0 && len(atExit) == 0 {
		return ""
	}
	var b strings.Builder
	first := unreachable
	if len(unreachable) == 0 {
		first = atExit
	}
	// "leak: 1 handle dropped while open (nothing can close it); first: ...",
	// "leak: 2 handles still open at a clean exit; first: ...", and both
	// when a run has both.
	var parts []string
	if n := total(unreachable); n > 0 {
		parts = append(parts, plural(n, "handle")+" dropped while open ("+map[bool]string{true: "nothing can close it", false: "nothing can close them"}[n == 1]+")")
	}
	if n := total(atExit); n > 0 {
		parts = append(parts, plural(n, "handle")+" still open at a clean exit")
	}
	fmt.Fprintf(&b, "leak: %s; first: %s opened in %s", strings.Join(parts, ", "), first[0].Kind, siteFunc(first[0].Site))
	if len(unreachable) > 0 {
		b.WriteString("\nunreachable while open (nobody can close them):")
		for _, f := range unreachable {
			b.WriteString("\n  " + f.line())
		}
	}
	if len(atExit) > 0 {
		b.WriteString("\nstill open when their process exited cleanly (w.Exit(0), or a termination that drained):")
		for _, f := range atExit {
			b.WriteString("\n  " + f.line())
		}
	}
	if capNote != "" {
		b.WriteString("\n" + capNote)
	}
	return b.String()
}

func (f Finding) line() string {
	s := fmt.Sprintf("%s %q, host %s incarnation %d, opened at %s", f.Kind, f.Name, f.Host, f.Inc, orKit(f.Site))
	if f.Count > 1 {
		s += fmt.Sprintf(" (x%d)", f.Count)
	}
	return s
}

func orKit(site string) string {
	if site == "" {
		return "(only the kit's and the runtime's frames)"
	}
	return site
}

// siteFunc is a site's function: "fn (file:line)" without the file.
func siteFunc(site string) string {
	if site == "" {
		return "(the kit)"
	}
	if i := strings.Index(site, " ("); i >= 0 {
		return site[:i]
	}
	return site
}

// kitFrames are the packages whose frames are hidden above the user's
// code: the tracking layer (dst's), the scheduler and the world under it,
// and race detection's device marker (a fake's op runs inside it).
var kitFrames = []string{
	"github.com/prince776/go-dst-kit/internal/sched.",
	"github.com/prince776/go-dst-kit/internal/devmark.",
	"github.com/prince776/go-dst-kit/internal/resourcetrack.",
	"github.com/prince776/go-dst-kit/dst.",
	"github.com/prince776/go-dst-kit/internal/simworld.",
}

func isKitFrame(fn string) bool {
	for _, p := range kitFrames {
		if strings.HasPrefix(fn, p) {
			return true
		}
	}
	return strings.HasPrefix(fn, "runtime.") || strings.HasPrefix(fn, "runtime/")
}

// Site is pcs' open site, "fn (file.go:line)": the first frame that is
// neither the kit's own tracking layer nor the runtime's. The names
// carry no arguments and no addresses, so it reads the same in every
// process that runs the seed. "" when the capture holds no such frame.
func Site(pcs []uintptr) string { return siteOf(pcs, false) }

// Site is the entry's open site: Site(e.PCs) for a handle of the World's
// FS or Net, SiteOwn's for one a fake registered.
func (e *Entry) Site() string { return siteOf(e.PCs, e.SkipOwn) }

// SiteOwn is the open site of a capture that starts inside a fake or a
// user-written device (dst.Opened): the program's call site. The first
// non-kit frame is the registering code's; the site is the first frame
// after it that is not in that code's package and not in a _test.go file
// (the wrapper a test puts between program and fake), else the first not
// in that package, else the first not in a _test.go file (program and fake
// in one package), else the first non-kit frame.
func SiteOwn(pcs []uintptr) string { return siteOf(pcs, true) }

func siteOf(pcs []uintptr, skipOwn bool) string {
	frs := runtime.CallersFrames(pcs)
	var all []runtime.Frame
	for {
		f, more := frs.Next()
		if f.Function != "" && !isKitFrame(f.Function) {
			if !skipOwn {
				return fmtFrame(f)
			}
			all = append(all, f)
		}
		if !more {
			break
		}
	}
	if len(all) == 0 {
		return ""
	}
	own := pkgOf(all[0].Function)
	for _, f := range all {
		if pkgOf(f.Function) != own && !strings.HasSuffix(f.File, "_test.go") {
			return fmtFrame(f)
		}
	}
	for _, f := range all {
		if pkgOf(f.Function) != own {
			return fmtFrame(f)
		}
	}
	for _, f := range all { // program and fake in one package (an internal test)
		if !strings.HasSuffix(f.File, "_test.go") {
			return fmtFrame(f)
		}
	}
	return fmtFrame(all[0])
}

func fmtFrame(f runtime.Frame) string {
	if f.File == "" {
		return f.Function
	}
	return f.Function + " (" + f.File + ":" + strconv.Itoa(f.Line) + ")"
}

// pkgOf is the import path of a function's package, from its symbol.
func pkgOf(fn string) string {
	i := strings.LastIndex(fn, "/")
	j := strings.Index(fn[i+1:], ".")
	if j < 0 {
		return fn
	}
	return fn[:i+1+j]
}

// frames is every frame of a capture, symbolized: a sort key that tells
// apart two call paths that reach the same user line. Not reported.
func frames(pcs []uintptr) string {
	var b strings.Builder
	frs := runtime.CallersFrames(pcs)
	for {
		f, more := frs.Next()
		b.WriteString(f.Function + " " + f.File + ":" + strconv.Itoa(f.Line) + "\n")
		if !more {
			return b.String()
		}
	}
}

// plural is "1 handle", "2 handles".
func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return strconv.Itoa(n) + " " + noun + "s"
}
