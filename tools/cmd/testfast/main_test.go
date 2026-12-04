package main

import (
	"slices"
	"testing"
)

func TestModuleOf(t *testing.T) {
	for path, want := range map[string]string{
		"dst/world.go":                      ".",
		"dstlint/dstlint.go":                "dstlint",
		"dstlintx/a.go":                     ".",
		"integration/dstgrpc/dstgrpc.go":    "integration/dstgrpc",
		"integration/dsthttp/dsthttp.go":    ".", // the core module's
		"examples/mistakes/wal/wal.go":      "examples",
		"tools/cmd/testfast/main.go":        "tools",
		"site/snippets/reference/x_test.go": "site/snippets",
		"site/guides/checks.md":             ".",
	} {
		if got := moduleOf(path); got != want {
			t.Errorf("moduleOf(%q) = %q, want %q", path, got, want)
		}
	}
}

// Checks: a change selects its package and every package whose code or
// tests reach it; go.mod, or a Go file in no package, selects all.
// Fails if: a dependent is missed, an unrelated package is picked, or a
// file of testdata isn't owned by the package above it.
func TestPick(t *testing.T) {
	root := "/r"
	pkgs := []pkg{
		{ImportPath: "m/a", Dir: "/r/a"},
		{ImportPath: "m/b", Dir: "/r/b", Deps: []string{"m/a"}},
		{ImportPath: "m/c", Dir: "/r/c", XTestImports: []string{"m/b"}},
		{ImportPath: "m/d", Dir: "/r/d"},
	}
	for _, tc := range []struct {
		files []string
		want  []string
	}{
		{[]string{"a/x.go"}, []string{"m/a", "m/b", "m/c"}},
		{[]string{"d/x.go"}, []string{"m/d"}},
		{[]string{"a/testdata/in.txt"}, []string{"m/a", "m/b", "m/c"}},
		{[]string{"go.mod"}, []string{"m/a", "m/b", "m/c", "m/d"}},
		{[]string{"nopkg/x.go"}, []string{"m/a", "m/b", "m/c", "m/d"}},
		{[]string{"a/README.md"}, []string{"m/a", "m/b", "m/c"}},
		{[]string{"docs/page.md"}, nil},
	} {
		got := pick(root, pkgs, tc.files)
		slices.Sort(got)
		if !slices.Equal(got, tc.want) {
			t.Errorf("%v: got %v, want %v", tc.files, got, tc.want)
		}
	}
}
