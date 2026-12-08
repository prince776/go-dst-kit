// Command dstupgrade is an internal tool for the kit's own forks and
// pre-release users: it rewrites a module written against go-dst-kit
// v0.2.x (or a main between v0.2.0 and v0.3.0) to the v0.3.0 API: the
// renames in the CHANGELOG's tables and in RENAMES.md (beside this file)
// that a program can do. It works from types, not text, so a rename touches only the kit's own names: a Crash method of
// your own, or a device's, is left alone.
//
// Run it in the module to upgrade, with the tree committed (review the
// result with git diff):
//
//	dstupgrade [-tags dstbugs] [packages]   (default ./...)
//
// It first bumps the go.mod's requirement of the kit to v0.3.0 (leaving a
// replace alone) and moves the import paths (a text change in every .go
// file under the current directory), then type-checks the packages, test
// files included, and rewrites what the old names left broken, repeating
// until nothing changes. It also rewrites what compiles but no longer
// means what it did: a behaviour-site h.Sometimes (v0.2's counting call)
// is h.Mark, with a note where the name still needs declaring in setup.
// And a helper declared in a _test.go file that takes a *testing.T, called
// with a simulation's T (h.T(check)), takes a testing.TB instead, with a
// note; one that then calls t.Run, t.Parallel or t.Deadline is left, with
// a hint.
// -tags names build tags whose files are rewritten too, in another load
// with the tags set. Last it lists what still fails to type-check, with
// a hint for the kit's names it can't rewrite, and what a rewrite leaves
// to check.
//
// Exit status: 0 if everything type-checks, 1 if problems are left, 2 on
// a usage or load error.
//
// It is the repository's own tool, for upgrading our adopter forks, and
// isn't published: build it here, cd tools && go build ./cmd/dstupgrade.
package main

import (
	"flag"
	"fmt"
	"go/token"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/semver"
	"golang.org/x/tools/go/packages"
)

const kit = "github.com/prince776/go-dst-kit"

func main() {
	tags := flag.String("tags", "", "comma-separated build tags: their files are rewritten too")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: dstupgrade [-tags list] [packages]")
		flag.PrintDefaults()
	}
	flag.Parse()
	patterns := flag.Args()
	if len(patterns) == 0 {
		patterns = []string{"./..."}
	}
	dir, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, "dstupgrade:", err)
		os.Exit(2)
	}
	var sets []string
	sets = append(sets, "")
	for _, t := range strings.Split(*tags, ",") {
		if t = strings.TrimSpace(t); t != "" {
			sets = append(sets, t)
		}
	}
	changed, problems, err := upgrade(dir, patterns, sets, os.Stdout)
	if err != nil {
		fmt.Fprintln(os.Stderr, "dstupgrade:", err)
		os.Exit(2)
	}
	fmt.Printf("dstupgrade: %d files changed, %d problems left\n", changed, problems)
	if problems > 0 {
		os.Exit(1)
	}
}

// upgrade rewrites the packages under dir, for each build-tag set, and
// prints what a rewrite leaves for the user to check and what is left.
// It returns how many files changed and how many problems are left.
func upgrade(dir string, patterns, tagSets []string, out io.Writer) (int, int, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return 0, 0, err
	}
	changed := map[string]bool{}
	modChanged, err := bumpKit(dir)
	if err != nil {
		return 0, 0, err
	}
	if err := moveImports(dir, changed); err != nil {
		return 0, 0, err
	}
	notes := map[string]string{}
	for _, tags := range tagSets {
		for pass := 0; ; pass++ {
			pkgs, err := load(dir, patterns, tags)
			if err != nil {
				return 0, 0, err
			}
			ed := newEditor(dir, notes)
			for _, p := range pkgs {
				ed.pkg(p)
			}
			n, err := ed.apply()
			if err != nil {
				return 0, 0, err
			}
			for f := range ed.files {
				changed[f] = true
			}
			if n == 0 {
				break
			}
			if pass == 8 {
				return 0, 0, fmt.Errorf("rewrites still changing files after %d passes", pass+1)
			}
		}
	}
	problems := 0
	seen := map[string]bool{}
	for _, tags := range tagSets {
		pkgs, err := load(dir, patterns, tags)
		if err != nil {
			return 0, 0, err
		}
		for _, p := range pkgs {
			for _, e := range p.Errors {
				if e.Kind == packages.ListError && strings.Contains(e.Msg, "# ") {
					continue // the compiler's summary of the type errors below
				}
				line := e.Error()
				if seen[line] {
					continue
				}
				seen[line] = true
				problems++
				if tags != "" {
					line += " (with -tags " + tags + ")"
				}
				fmt.Fprintln(out, rel(dir, line))
				if h := hint(e.Msg); h != "" {
					fmt.Fprintln(out, "\t"+h)
				}
			}
		}
	}
	for _, k := range sortedKeys(notes) {
		fmt.Fprintln(out, "to check: "+rel(dir, k)+": "+notes[k])
	}
	if modChanged {
		fmt.Fprintf(out, "go.mod now requires %s %s. Until that release is published `go mod tidy` can't fetch it: point a go.work at a checkout of the kit instead (go work init . && go work edit -replace %s=/path/to/go-dst-kit), and drop the replace once the release is out.\n", kit, kitVersion, kit)
	}
	return len(changed), problems, nil
}

func rel(dir, line string) string { return strings.TrimPrefix(line, dir+string(filepath.Separator)) }

// kitVersion is the release dstupgrade upgrades a module to.
const kitVersion = "v0.3.0"

// bumpKit sets the go.mod's requirement of the kit to the release
// dstupgrade upgrades to, unless the kit is replaced (a replaced
// requirement's version means nothing) or the requirement is already that
// or newer. It returns whether the go.mod changed.
func bumpKit(dir string) (bool, error) {
	path := filepath.Join(dir, "go.mod")
	data, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	f, err := modfile.Parse(path, data, nil)
	if err != nil {
		return false, err
	}
	var req *modfile.Require
	for _, r := range f.Require {
		if r.Mod.Path == kit {
			req = r
			break
		}
	}
	if req == nil {
		return false, nil // not a kit module
	}
	for _, r := range f.Replace {
		if r.Old.Path == kit && (r.Old.Version == "" || r.Old.Version == req.Mod.Version) {
			return false, nil
		}
	}
	if semver.Compare(req.Mod.Version, kitVersion) >= 0 {
		return false, nil
	}
	if err := f.AddRequire(kit, kitVersion); err != nil {
		return false, err
	}
	f.Cleanup()
	out, err := f.Format()
	if err != nil {
		return false, err
	}
	return true, os.WriteFile(path, out, 0o644)
}

func load(dir string, patterns []string, tags string) ([]*packages.Package, error) {
	cfg := &packages.Config{
		// NeedDeps type-checks the dependencies from source too: export
		// data is the toolchain's, in a format an older x/tools can't
		// read (Go 1.27's is version 5), and this must work on any Go.
		Mode:  packages.NeedName | packages.NeedFiles | packages.NeedSyntax | packages.NeedTypes | packages.NeedTypesInfo | packages.NeedImports | packages.NeedDeps,
		Dir:   dir,
		Tests: true,
		Fset:  token.NewFileSet(),
	}
	if tags != "" {
		cfg.BuildFlags = []string{"-tags=" + tags}
	}
	pkgs, err := packages.Load(cfg, patterns...)
	if err != nil {
		return nil, err
	}
	// A package with tests comes three times (the package, the package
	// with its tests, the external tests): keep the test variants, which
	// hold every file, and the plain package only where it has none.
	tested := map[string]bool{}
	for _, p := range pkgs {
		if p.ForTest != "" {
			tested[p.ForTest] = true
		}
	}
	var keep []*packages.Package
	for _, p := range pkgs {
		if p.ForTest == "" && tested[p.PkgPath] && !strings.HasSuffix(p.ID, ".test") {
			continue
		}
		if strings.HasSuffix(p.ID, ".test") { // the generated main
			continue
		}
		keep = append(keep, p)
	}
	return keep, nil
}

// moved is the import paths that moved, as prefixes of kit paths.
var moved = []struct{ from, to string }{
	{"/faults", "/fault/faults"},
	{"/dstbugs", "/dst/dstbugs"},
	{"/check", "/dsttest/check"},
	{"/dsthttp", "/integration/dsthttp"},
	{"/dstgrpc", "/integration/dstgrpc"},
	{"/contrib/", "/integration/x/"},
	{"/experimental/shrink", "/dsttest/shrink"},
}

// movePath is p's new path, or p.
func movePath(p string) string {
	for _, m := range moved {
		old := kit + m.from
		if p == old || strings.HasSuffix(m.from, "/") && strings.HasPrefix(p, old) {
			return kit + m.to + strings.TrimPrefix(p, old)
		}
	}
	return p
}

// moveImports rewrites the moved import paths in every .go file under
// dir (as go list walks it: no testdata, vendor, or . and _ directories).
// The packages can't load before this: their imports don't resolve.
func moveImports(dir string, changed map[string]bool) error {
	return filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			n := d.Name()
			if path != dir && (n == "testdata" || n == "vendor" || strings.HasPrefix(n, ".") || strings.HasPrefix(n, "_")) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		out, err := moveFileImports(path, src)
		if err != nil || out == nil {
			return err
		}
		changed[path] = true
		return os.WriteFile(path, out, 0o644)
	})
}

// sortedKeys is m's keys in order.
func sortedKeys[V any](m map[string]V) []string {
	var ks []string
	for k := range m {
		ks = append(ks, k)
	}
	slices.Sort(ks)
	return ks
}
