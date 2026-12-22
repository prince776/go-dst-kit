// Package subst is the one table of what Go code becomes on a World:
// every standard-library object (and construct) that escapes the World,
// with the rule dstlint reports it under, the advice it gives, what
// dstmigrate does with it, and the dst API that replaces it. dstlint
// detects from it, dstmigrate takes its file and process rewrites from
// it, and the site's substitutions page is generated from its Rows.
//
// Verified:
//   - [table-covers-dst] Every exported function, type and World method
//     of package dst replaces something an entry names (its World), or
//     is listed in NotReplacements with why it replaces nothing.
//   - [table-rows-match] Every entry's rows exist, every row is some
//     entry's, and every entry dstmigrate rewrites is on the page.
//   - [table-rewrites-tested] Every object an entry says dstmigrate
//     rewrites appears in dstmigrate's test sources.
//   - [page-generated] The table on the substitutions page is Rows,
//     rendered (go test -run TestPage -update writes it).
package subst

// Kind is what an entry names.
type Kind int

const (
	Func   Kind = iota // a package-level function
	Type               // a type
	Var                // a package-level variable
	Method             // a method: Recv names its receiver's type
	Result             // a function whose result must be used
	Syntax             // a language construct (Name describes it)
)

// Migrate is what dstmigrate does with an entry's uses.
type Migrate int

const (
	Leave   Migrate = iota // nothing: dstlint reports it, a person decides
	Rewrite                // rewrites it to its World form
	Report                 // keeps it and reports it (no exact World form)
)

// Entry is one object and its World form.
type Entry struct {
	Kind Kind
	Pkg  string // its package's path
	Recv string // a method's receiver type name
	Name string
	// Rule is the dstlint rule that reports it; Why what is wrong
	// ("escapes the World" when empty); Use the replacement or advice.
	Rule, Why, Use string
	// Custom marks an entry dstlint reports in code of its own (its
	// message is the rule's), not from the table.
	Custom bool
	// Quiet marks an entry dstlint doesn't report: what makes it (os.Open
	// for an *os.File) is reported instead.
	Quiet   bool
	Migrate Migrate
	// World names the dst API that replaces it: "Mutex", "World.Now".
	World []string
	// Rows are the substitutions page rows it belongs to.
	Rows []string
}

// Row is one row of the substitutions page: markdown cells.
type Row struct {
	ID, Go, World, Notes string
}

// key identifies an object: package path, receiver type, name.
type key struct{ pkg, recv, name string }

var index = func() map[key]*Entry {
	m := map[key]*Entry{}
	for i := range Entries {
		e := &Entries[i]
		if e.Kind != Syntax {
			m[key{e.Pkg, e.Recv, e.Name}] = e
		}
	}
	return m
}()

// Lookup finds the entry for an object: its package path, its receiver
// type's name ("" unless a method) and its name.
func Lookup(pkg, recv, name string) (*Entry, bool) {
	e, ok := index[key{pkg, recv, name}]
	return e, ok
}

// Listed reports whether a package has any entry.
func Listed(pkg string) bool { return listed[pkg] }

var listed = func() map[string]bool {
	m := map[string]bool{}
	for _, e := range Entries {
		if e.Pkg != "" {
			m[e.Pkg] = true
		}
	}
	return m
}()

// NotReplacements are dst's exported API that replaces no standard
// object, each with why.
var NotReplacements = map[string]string{
	"As":           "finds a capability through Unwrap: no std counterpart",
	"Buggify":      "a fault point in the program's own code",
	"Work":         "marks work that takes time, for the simulation",
	"ErrHostNotIP": "the typed UDP helpers' error for a host with no IP: no std counterpart",
	"Call":         "a fault point around a service call",
	"Callback":     "marks a fake's call back into the program for race detection (test code)",
	"Do":           "a fault point around a service call",
	"Inject":       "a fault point in a fake",
	"Opened":       "registers a fake's resource with the leak detectors (test code)",
	"Tracker":      "a fake's leak-tracking record (Opened's result)",
	"Step":         "a stop point inside a Call (its result is a Result entry)",
	"Device":       "the World's devices",
	"Devices":      "the World's devices",
	"LookupDevice": "the World's devices",
	"OnlyDevice":   "the World's devices",
	"Logf":         "the simulation's event log",
	"ProcessName":  "the simulated process's name",
	"Simulated":    "tells a simulated World from the real one",
	"Or":           "the World to use when one may be nil",
	"WithWorld":    "a context carrying the World: nothing std replaces",
	"FromContext":  "the World a context carries: nothing std replaces",
	"Current":      "the calling goroutine's World: dstlint's current rule",
	"SyncDir":      "a pattern (open a directory, Sync it), not one std object",
	"RecvOnly":     "wraps a raw channel another package owns",
	"OnDone":       "a callback form of <-ctx.Done()",
	"MakeChan":     "make(chan): the make-chan Syntax entry",
	"Chmoder":      "an optional capability of an FS",
	"Chtimeser":    "an optional capability of an FS",
	"Linker":       "an optional capability of an FS",
	"TempMaker":    "an optional capability of an FS",
	"Truncater":    "an optional capability of an FS",
	"Unwrapper":    "an optional capability of an FS",
	"FileLocker":   "an optional capability of an FS",
	"FS":           "the World's filesystem: World.FS",
	"Net":          "the World's network: World.Net",
	"Rand":         "the World's randomness: World.Rand",
	"MathRand":     "math/rand's API on the World: World.MathRand",
	"Decision":     "a fault point's outcome",
	"None":         "a fault point's outcome",
	"Fail":         "a fault point's outcome",
	"FailAfter":    "a fault point's outcome",
	"Default":      "a select's default case: the select Syntax entry",
	"Errors":       "a fault point's errors",
	"Op":           "a fault point's operation",
	"World":        "the World itself",
	"ErrInjected":  "a fault point's default error",
	"ErrLocked":    "LockFile's error",
	"ErrStopped":   "Step's error",
}
