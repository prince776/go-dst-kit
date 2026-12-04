package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const lawFile = `package p

// F does a thing.
//
// Verified:
//   - [p-law] it does the thing
func F() {}
`

const goodTest = `package p

import "testing"

// Verifies: [p-law]
// Fails if: it doesn't.
func TestF(t *testing.T) {}
`

// tree writes files (path -> content) under a fresh root.
func tree(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for p, c := range files {
		os.MkdirAll(filepath.Dir(filepath.Join(root, p)), 0o755)
		if err := os.WriteFile(filepath.Join(root, p), []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// Checks: each rule fires on its bad input, and good books pass.
// Fails if: a rule misses the input it is for, or reports good books.
func TestRules(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files map[string]string
		want  string
	}{
		{"good", map[string]string{"p/f.go": lawFile, "p/f_test.go": goodTest, "tools/laws-allow.txt": ""},
			"laws: 1 declared, each with a test; 1 tests, 1 naming a law, 0 listed in laws-allow.txt, 0 under its directories"},
		{"untested", map[string]string{"p/f.go": lawFile, "tools/laws-allow.txt": ""},
			"p/f.go:6: law [p-law] has no test naming it"},
		{"twice", map[string]string{"p/f.go": lawFile, "q/g.go": strings.Replace(lawFile, "package p", "package q", 1), "p/f_test.go": goodTest, "tools/laws-allow.txt": ""},
			"law [p-law] is declared more than once: p/f.go:6, q/g.go:6"},
		{"twice-allowed", map[string]string{"p/f.go": lawFile, "q/g.go": strings.Replace(lawFile, "package p", "package q", 1), "p/f_test.go": goodTest, "tools/laws-allow.txt": "duplicate p-law\n"},
			"laws: 1 declared"},
		{"unknown", map[string]string{"p/f.go": lawFile, "p/f_test.go": strings.Replace(goodTest, "[p-law]", "[p-law], [nope]", 1), "tools/laws-allow.txt": ""},
			"p/f_test.go:7 TestF: names [nope], which no Verified list declares"},
		{"continued", map[string]string{"p/f.go": lawFile, "p/f_test.go": strings.Replace(goodTest, "[p-law]\n", "\n//   [p-law]\n", 1), "tools/laws-allow.txt": ""},
			"laws: 1 declared, each with a test"},
		{"unmarked", map[string]string{"p/f.go": lawFile, "p/f_test.go": goodTest + "\nfunc TestG(t *testing.T) {}\n", "tools/laws-allow.txt": ""},
			"p/f_test.go: TestG has no // Verifies: line"},
		{"unmarked-allowed-dir", map[string]string{"p/f.go": lawFile, "p/f_test.go": goodTest, "ex/x_test.go": "package ex\n\nfunc TestX(t *testing.T) {}\n", "tools/laws-allow.txt": "ex/\n"},
			"0 listed in laws-allow.txt, 1 under its directories"},
		{"allowed-gone", map[string]string{"p/f.go": lawFile, "p/f_test.go": goodTest, "tools/laws-allow.txt": "p/f_test.go TestGone\n"},
			"tools/laws-allow.txt: p/f_test.go TestGone doesn't exist any more: remove the line"},
		{"allowed-marked", map[string]string{"p/f.go": lawFile, "p/f_test.go": goodTest, "tools/laws-allow.txt": "p/f_test.go TestF\n"},
			"tools/laws-allow.txt: p/f_test.go TestF has a Verifies line now: remove the line"},
		{"dup-stale", map[string]string{"p/f.go": lawFile, "p/f_test.go": goodTest, "tools/laws-allow.txt": "duplicate p-law\n"},
			"tools/laws-allow.txt: [p-law] isn't declared twice any more: remove the line"},
		{"testdata-skipped", map[string]string{"p/f.go": lawFile, "p/f_test.go": goodTest, "p/testdata/x_test.go": "package x\n\nfunc TestX(t *testing.T) {}\n", "tools/laws-allow.txt": ""},
			"laws: 1 declared, each with a test; 1 tests"},
		{"bad-allow", map[string]string{"tools/laws-allow.txt": "what is this\n"},
			"tools/laws-allow.txt: can't read 'what is this'"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out, errs strings.Builder
			run(tree(t, tc.files), false, &out, &errs)
			if got := out.String() + errs.String(); !strings.Contains(got, tc.want) {
				t.Fatalf("want %q in:\n%s", tc.want, got)
			}
		})
	}
}

// Checks: --list prints each law with the tests naming it.
func TestList(t *testing.T) {
	var out, errs strings.Builder
	run(tree(t, map[string]string{"p/f.go": lawFile, "p/f_test.go": goodTest, "tools/laws-allow.txt": ""}), true, &out, &errs)
	if want := "[p-law] p/f.go:6\n    p/f_test.go:7 TestF\n"; !strings.HasPrefix(out.String(), want) {
		t.Fatalf("got %q, want it to start %q", out.String(), want)
	}
}
