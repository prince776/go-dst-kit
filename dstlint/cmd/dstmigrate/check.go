package main

import (
	"fmt"
	"go/build"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/tools/go/packages"
)

// The tool's own check of what it wrote: every package of the module,
// with its tests, type-checked for this platform and for those that the
// files this run could not see (build constraints) are built on.

// platform is one build configuration.
type platform struct {
	goos, goarch string
	cgo          bool
	tags         string // comma-separated
}

func (p platform) String() string {
	s := p.goos + "/" + p.goarch
	if p.cgo != build.Default.CgoEnabled {
		s += fmt.Sprintf(" CGO_ENABLED=%d", map[bool]int{true: 1}[p.cgo])
	}
	if p.tags != "" {
		s += " -tags=" + p.tags
	}
	return s
}

func hostPlatform() platform {
	return platform{goos: build.Default.GOOS, goarch: build.Default.GOARCH, cgo: build.Default.CgoEnabled, tags: goflagsTags()}
}

// goflagsTags are the -tags of GOFLAGS, which a -tags build flag of ours
// would replace.
func goflagsTags() string {
	for _, f := range strings.Fields(os.Getenv("GOFLAGS")) {
		if v, ok := strings.CutPrefix(strings.TrimPrefix(f, "-"), "-tags="); ok {
			return v
		}
		if v, ok := strings.CutPrefix(f, "-tags="); ok {
			return v
		}
	}
	return ""
}

// ports are the GOOS/GOARCH pairs a platform is looked for in, the
// common ones first.
var ports = []string{"linux/amd64", "linux/arm64", "darwin/arm64", "darwin/amd64", "windows/amd64", "windows/arm64",
	"linux/386", "linux/arm", "windows/386", "freebsd/amd64", "openbsd/amd64", "netbsd/amd64", "dragonfly/amd64",
	"illumos/amd64", "solaris/amd64", "aix/ppc64", "plan9/amd64", "js/wasm", "wasip1/wasm", "android/arm64", "ios/arm64",
	"linux/riscv64", "linux/ppc64le", "linux/ppc64", "linux/s390x", "linux/loong64", "linux/mips", "linux/mipsle",
	"linux/mips64", "linux/mips64le"}

// ignoredFile is a .go file of a migrated package that this run's build
// left out.
type ignoredFile struct {
	name string
	// on are platforms that build it; none if it is only built with the
	// "ignore" tag (a generator), or with none this tool knows.
	on []platform
}

// ignoredFiles finds the .go files of pkgs that their build constraints
// leave out, with the platforms that build each.
func ignoredFiles(pkgs []*packages.Package) []ignoredFile {
	seen := map[string]bool{}
	var out []ignoredFile
	for _, p := range pkgs {
		for _, name := range p.IgnoredFiles {
			base := filepath.Base(name)
			if !strings.HasSuffix(name, ".go") || seen[name] || strings.HasPrefix(base, "_") || strings.HasPrefix(base, ".") {
				continue
			}
			seen[name] = true
			out = append(out, ignoredFile{name: name, on: platformsOf(name)})
		}
	}
	slices.SortFunc(out, func(a, b ignoredFile) int { return strings.Compare(a.name, b.name) })
	return out
}

// platformsOf finds platforms that build the file: one for each
// operating system its name or constraint names, where that system
// builds it, else one that does.
func platformsOf(name string) []platform {
	f, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.ImportsOnly|parser.ParseComments)
	if err != nil {
		return nil
	}
	cgo := false
	for _, im := range f.Imports {
		if p, _ := strconv.Unquote(im.Path.Value); p == "C" {
			cgo = true
		}
	}
	constrained := map[string]bool{}
	for _, cg := range f.Comments {
		if cg.Pos() >= f.Package {
			break
		}
		for _, c := range cg.List {
			if e, err := constraint.Parse(c.Text); err == nil {
				walkTags(e, constrained)
			}
		}
	}
	tags := maps.Clone(constrained)
	for _, part := range strings.Split(strings.TrimSuffix(filepath.Base(name), ".go"), "_")[1:] {
		tags[part] = false
	}
	goosNames, custom := map[string]bool{}, []string{}
	for _, port := range ports {
		goos, goarch, _ := strings.Cut(port, "/")
		goosNames[goos] = true
		goosNames[goarch] = false
	}
	var named []string
	for _, t := range slices.Sorted(maps.Keys(tags)) {
		_, known := goosNames[t]
		switch {
		case goosNames[t]:
			named = append(named, t)
		case known || t == "unix" || t == "cgo" || t == "gc" || t == "gccgo" || strings.HasPrefix(t, "go1.") || t == "test":
		case strings.HasPrefix(t, "goexperiment.") || strings.Contains(t, "."):
		default:
			if _, ok := constrained[t]; ok {
				custom = append(custom, t)
			}
		}
	}
	if slices.Contains(custom, "ignore") {
		return nil
	}
	if len(custom) > 6 {
		custom = custom[:6]
	}
	// Tag sets, fewest first.
	var sets [][]string
	for n := range 1 << len(custom) {
		var set []string
		for i, t := range custom {
			if n&(1<<i) != 0 {
				set = append(set, t)
			}
		}
		sets = append(sets, set)
	}
	slices.SortStableFunc(sets, func(a, b []string) int { return len(a) - len(b) })
	host := hostPlatform()
	find := func(goos string) (platform, bool) {
		for _, set := range sets {
			for _, c := range []bool{host.cgo, !host.cgo} {
				if cgo && !c {
					continue
				}
				for _, port := range append([]string{host.goos + "/" + host.goarch}, ports...) {
					os_, arch, _ := strings.Cut(port, "/")
					if goos != "" && os_ != goos {
						continue
					}
					all := set
					if host.tags != "" {
						all = append(strings.Split(host.tags, ","), set...)
					}
					ctxt := build.Default
					ctxt.GOOS, ctxt.GOARCH, ctxt.CgoEnabled, ctxt.BuildTags = os_, arch, c, all
					if ok, err := ctxt.MatchFile(filepath.Dir(name), filepath.Base(name)); ok && err == nil {
						return platform{goos: os_, goarch: arch, cgo: c, tags: strings.Join(all, ",")}, true
					}
				}
			}
		}
		return platform{}, false
	}
	var out []platform
	for _, goos := range named {
		if p, ok := find(goos); ok {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		if p, ok := find(""); ok {
			out = append(out, p)
		}
	}
	return out
}

// walkTags adds every tag e names to tags (Eval stops early).
func walkTags(e constraint.Expr, tags map[string]bool) {
	switch e := e.(type) {
	case *constraint.TagExpr:
		tags[e.Tag] = false
	case *constraint.NotExpr:
		walkTags(e.X, tags)
	case *constraint.AndExpr:
		walkTags(e.X, tags)
		walkTags(e.Y, tags)
	case *constraint.OrExpr:
		walkTags(e.X, tags)
		walkTags(e.Y, tags)
	}
}

// checkPatterns are what the check loads: the run's packages and every
// package of their modules, whose callers a changed signature breaks.
func checkPatterns(pkgs []*packages.Package, args []string) []string {
	out := slices.Clone(args)
	for _, p := range pkgs {
		if m := p.Module; m != nil && m.Main && !slices.Contains(out, m.Path+"/...") {
			out = append(out, m.Path+"/...")
		}
	}
	return out
}

// noCgo is the type checker's error for a package that imports C and that
// cgo didn't run on: it says nothing about the Go code.
const noCgo = "could not import C (no metadata for C)"

// withoutCgo is the errors of a package cgo didn't run on without those
// that only say so: noCgo and, on some hosts, the C compiler's output
// (the go command's, which it heads with "# " and the package).
func withoutCgo(errs []packages.Error) []packages.Error {
	return slices.DeleteFunc(slices.Clone(errs), func(e packages.Error) bool {
		return strings.Contains(e.Msg, noCgo) || e.Kind == packages.ListError && strings.HasPrefix(e.Msg, "# ")
	})
}

// typeErrors type-checks patterns and their tests for one platform, the
// overlay's files in place of the disk's, and returns each package's
// errors, and the cgo packages it could not check.
func typeErrors(on platform, overlay map[string][]byte, patterns []string) (errs map[string][]packages.Error, unchecked []string, err error) {
	cfg := &packages.Config{
		Mode:    packages.NeedName | packages.NeedFiles | packages.NeedCompiledGoFiles | packages.NeedImports | packages.NeedTypes | packages.NeedSyntax,
		Tests:   true,
		Overlay: overlay,
		Env: append(os.Environ(), "GOOS="+on.goos, "GOARCH="+on.goarch,
			"CGO_ENABLED="+map[bool]string{true: "1", false: "0"}[on.cgo]),
	}
	if on.tags != "" {
		cfg.BuildFlags = []string{"-tags=" + on.tags}
	}
	pkgs, err := packages.Load(cfg, patterns...)
	if err != nil {
		return nil, nil, err
	}
	out := map[string][]packages.Error{}
	for _, p := range pkgs {
		if slices.ContainsFunc(p.Errors, func(e packages.Error) bool { return strings.Contains(e.Msg, noCgo) }) {
			p.Errors = withoutCgo(p.Errors)
			if !slices.Contains(unchecked, p.PkgPath) {
				unchecked = append(unchecked, p.PkgPath)
			}
		}
		var typed []packages.Error
		for _, e := range p.Errors {
			if e.Kind == packages.TypeError || e.Kind == packages.ParseError {
				typed = append(typed, e)
			}
		}
		if len(typed) == 0 {
			typed = p.Errors
		}
		// "could not import" hides why; the imported package says.
		for i, e := range typed {
			if _, rest, ok := strings.Cut(e.Msg, "could not import "); ok {
				path, _, _ := strings.Cut(rest, " ")
				if dep := p.Imports[path]; dep != nil && len(dep.Errors) > 0 {
					typed[i].Msg = "could not import " + path + ": " + dep.Errors[0].Msg
				}
			}
		}
		if len(typed) > 0 {
			out[p.ID] = typed
		}
	}
	return out, unchecked, nil
}

// output is what a run wrote, as the check needs it.
type output struct {
	written, original map[string][]byte // by file; written also under -n
	placeholders      map[string][]byte // files declaring __w, for the check only
	run               map[string]bool   // every file of the run's packages
}

// compileCheck type-checks what the run wrote and reports every error
// that the migration brought: one in a package that compiled for that
// platform before. __w, the deliberate placeholder, is declared for the
// check, so it hides no other error and is none itself. It reports
// whether the result compiles.
func compileCheck(out output, patterns []string, ignored []ignoredFile, dryRun, tests bool) bool {
	platforms := []platform{hostPlatform()}
	for _, f := range ignored {
		for _, p := range f.on {
			if !slices.Contains(platforms, p) {
				platforms = append(platforms, p)
			}
		}
	}
	after := maps.Clone(out.written)
	maps.Copy(after, out.placeholders)
	found := map[string][]string{} // error -> platforms
	var order []string
	noCheck := map[string][]string{} // cgo package -> platforms
	defer func() {
		for _, pkg := range slices.Sorted(maps.Keys(noCheck)) {
			fmt.Fprintf(os.Stderr, "dstmigrate: NOT checked: %s uses cgo, and cgo did not run for %s (it needs a C compiler and headers for the platform, and every package it imports to compile)\n",
				pkg, strings.Join(noCheck[pkg], ", "))
		}
	}()
	for _, on := range platforms {
		errs, unchecked, err := typeErrors(on, after, patterns)
		for _, pkg := range unchecked {
			noCheck[pkg] = append(noCheck[pkg], on.String())
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "dstmigrate: could not type-check the result for %s: %v\n", on, err)
			return false
		}
		if len(errs) == 0 {
			continue
		}
		before, _, err := typeErrors(on, out.original, patterns)
		if err != nil {
			fmt.Fprintf(os.Stderr, "dstmigrate: could not type-check the original for %s: %v\n", on, err)
			return false
		}
		for _, id := range slices.Sorted(maps.Keys(errs)) {
			if len(before[id]) > 0 {
				fmt.Fprintf(os.Stderr, "dstmigrate: %s did not compile for %s before the migration either (%s): not checked there\n", id, on, before[id][0].Msg)
				continue
			}
			for _, e := range errs[id] {
				msg := e.Msg
				if strings.Contains(msg, "could not import github.com/prince776/go-dst-kit") {
					msg += " (does the module require the kit? go get the package, then go vet ./...; nothing past this import was checked)"
				}
				line := e.Pos + ": " + msg
				if e.Pos == "" || e.Pos == "-" {
					line = msg
				}
				if !slices.Contains(order, line) {
					order = append(order, line)
				}
				if !slices.Contains(found[line], on.String()) {
					found[line] = append(found[line], on.String())
				}
			}
		}
	}
	if len(order) == 0 {
		return true
	}
	left := "The files are left rewritten: finish these places by hand, or restore the files from version control."
	if dryRun {
		left = "Nothing was written (-n); the positions are in the printed files."
	}
	fmt.Fprintf(os.Stderr, "dstmigrate: the rewritten code does NOT compile, beyond any __w listed above:\n")
	for _, line := range order {
		fmt.Fprintf(os.Stderr, "  %s [%s]\n", line, strings.Join(found[line], ", "))
	}
	outside := func(l string) bool {
		file, _, _ := strings.Cut(l, ".go:")
		return !out.run[file+".go"] && strings.Contains(l, "dst.Chan[")
	}
	if slices.ContainsFunc(order, outside) {
		fmt.Fprintln(os.Stderr, "A package this run didn't migrate uses a channel it retyped: name both in one run (dstmigrate ./a ./b, or ./...).")
	}
	if !tests && slices.ContainsFunc(order, func(l string) bool { return strings.Contains(l, "_test.go:") }) {
		fmt.Fprintln(os.Stderr, "Test files were not rewritten: -tests rewrites them too.")
	}
	fmt.Fprintln(os.Stderr, left)
	return false
}
