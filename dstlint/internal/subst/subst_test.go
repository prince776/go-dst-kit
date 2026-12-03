package subst

import (
	"flag"
	"go/types"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"golang.org/x/tools/go/packages"
)

var update = flag.Bool("update", false, "write the substitutions page's table")

// repo is the repository's root, or "" outside one (a module zip).
func repo(t *testing.T) string {
	_, here, _, _ := runtime.Caller(0)
	root := filepath.Join(filepath.Dir(here), "..", "..", "..")
	if _, err := os.Stat(filepath.Join(root, "dst", "world.go")); err != nil {
		t.Skip("not in the go-dst-kit repository")
	}
	return root
}

// Verifies: [table-covers-dst]
// Fails if: an exported function, type or World method of dst has no
// entry naming it and isn't in NotReplacements, or an entry or
// NotReplacements names something dst doesn't have.
func TestCoversDst(t *testing.T) {
	root := repo(t)
	pkgs, err := packages.Load(&packages.Config{Mode: packages.NeedTypes | packages.NeedName, Dir: root}, "./dst")
	if err != nil || len(pkgs) != 1 || pkgs[0].Types == nil {
		t.Fatalf("loading dst: %v", err)
	}
	have := map[string]bool{}
	scope := pkgs[0].Types.Scope()
	for _, name := range scope.Names() {
		obj := scope.Lookup(name)
		if !obj.Exported() {
			continue
		}
		have[name] = true
		if name == "World" {
			ms := types.NewMethodSet(types.NewPointer(obj.Type()))
			for i := range ms.Len() {
				if m := ms.At(i).Obj(); m.Exported() {
					have["World."+m.Name()] = true
				}
			}
		}
	}
	named := map[string]bool{}
	for _, e := range Entries {
		for _, w := range e.World {
			named[w] = true
		}
	}
	for _, name := range slices.Sorted(func(yield func(string) bool) {
		for k := range have {
			if !yield(k) {
				return
			}
		}
	}) {
		if !named[name] && NotReplacements[name] == "" && NotReplacements[strings.TrimPrefix(name, "World.")] == "" {
			t.Errorf("dst.%s replaces something no entry names: add an entry (or NotReplacements, with why)", name)
		}
	}
	for w := range named {
		if !have[w] {
			t.Errorf("an entry names dst.%s, which dst doesn't have", w)
		}
	}
	for w := range NotReplacements {
		if !have[w] && !have["World."+w] {
			t.Errorf("NotReplacements names %s, which dst doesn't have", w)
		}
	}
}

// Verifies: [table-rows-match]
// Fails if: an entry names a row that doesn't exist, a row is no entry's,
// or an entry dstmigrate rewrites isn't on the page.
func TestRowsMatch(t *testing.T) {
	ids := map[string]bool{}
	for _, r := range Rows {
		if ids[r.ID] {
			t.Errorf("row %s twice", r.ID)
		}
		ids[r.ID] = true
	}
	used := map[string]bool{}
	for _, e := range Entries {
		for _, r := range e.Rows {
			if !ids[r] {
				t.Errorf("%s.%s names row %s, which doesn't exist", e.Pkg, e.Name, r)
			}
			used[r] = true
		}
		if e.Migrate == Rewrite && len(e.Rows) == 0 && e.Kind != Syntax && !strings.HasPrefix(e.Pkg, "net/http") && e.Pkg != "google.golang.org/grpc" {
			t.Errorf("dstmigrate rewrites %s.%s, but no row on the page shows it", e.Pkg, e.Name)
		}
	}
	for _, r := range Rows {
		if !used[r.ID] {
			t.Errorf("row %s is no entry's", r.ID)
		}
	}
}

// Verifies: [table-rewrites-tested]
// Fails if: an entry says dstmigrate rewrites it, and no dstmigrate test
// source uses it.
func TestRewritesTested(t *testing.T) {
	_, here, _, _ := runtime.Caller(0)
	dir := filepath.Join(filepath.Dir(here), "..", "..", "cmd", "dstmigrate")
	var src strings.Builder
	filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && (strings.HasSuffix(p, ".txt") || strings.HasSuffix(p, "_test.go")) {
			b, _ := os.ReadFile(p)
			src.Write(b)
		}
		return nil
	})
	all := src.String()
	for _, e := range Entries {
		if e.Migrate != Rewrite || e.Kind == Syntax {
			continue
		}
		base := e.Pkg[strings.LastIndex(e.Pkg, "/")+1:]
		if base == "v2" {
			base = "rand"
		}
		var want []string
		switch e.Kind {
		case Method:
			want = []string{"." + e.Name + "("}
		default:
			want = []string{base + "." + e.Name}
		}
		if !slices.ContainsFunc(want, func(w string) bool { return strings.Contains(all, w) }) {
			t.Errorf("dstmigrate rewrites %s %s.%s, but no test of it uses %q", map[Kind]string{Func: "func", Type: "type", Var: "var", Method: "method"}[e.Kind], e.Pkg, e.Name, want[0])
		}
	}
}

const begin, end = "<!-- generated: dstlint/internal/subst (go test -run TestPage -update) -->", "<!-- end generated -->"

// render is the page's table.
func render() string {
	var b strings.Builder
	b.WriteString("| Go | World | Notes |\n|---|---|---|\n")
	for _, r := range Rows {
		b.WriteString("| " + r.Go + " | " + r.World + " | " + r.Notes + " |\n")
	}
	return b.String()
}

// Verifies: [page-generated]
// Fails if: the table between the markers on the substitutions page isn't
// Rows rendered (or the markers are missing).
func TestPage(t *testing.T) {
	root := repo(t)
	path := filepath.Join(root, "site", "reference", "substitutions.md")
	page, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	s := string(page)
	i, j := strings.Index(s, begin), strings.Index(s, end)
	if i < 0 || j < i {
		t.Fatalf("%s: no %q ... %q markers", path, begin, end)
	}
	want := s[:i+len(begin)] + "\n" + render() + s[j:]
	if want == s {
		return
	}
	if *update {
		if err := os.WriteFile(path, []byte(want), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	t.Errorf("%s's table isn't the substitution table: go test ./internal/subst -run TestPage -update", path)
}
