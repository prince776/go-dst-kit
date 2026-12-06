package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// nestTree writes a recovered nest tree: the files the case gives, with
// their contents (the scenario directories are implicit in the paths).
type nestTree map[string]string

func (tr nestTree) write(t *testing.T) string {
	d := t.TempDir()
	for name, data := range tr {
		p := filepath.Join(d, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return d
}

var nest5000 = strings.Repeat("n", 5000)

// Checks: nestCheck reads NEST_DONE and tells ok / LOST / there / early
// per scenario, with (synced:X) and lost:X shapes in scenario order, and
// where g's file is.
// Fails if: a scenario's held rule, the done rule for f, or the output's
// shape order changes.
func TestNestShapes(t *testing.T) {
	full := nestTree{
		"a/f": nest5000, "b/f": nest5000, "c/f": nest5000, "d/e/f": nest5000,
		"e/g/f": nest5000, "f/dst": nest5000, "g/dst": nest5000,
	}
	withSrc := func(tr nestTree) nestTree {
		tr["src-f"] = nest5000
		tr["src-g"] = nest5000
		return tr
	}
	cases := []struct {
		name string
		done string
		tr   nestTree
		want string
	}{
		{"before: nothing done, sources there", "", withSrc(nestTree{}),
			"none\ta=early b=early c=early d=early e=early f=there g=there (g's file: src-g)"},
		{"after: every fsync returned, all there", "a b c d e f g", full,
			"(synced:a) (synced:b) (synced:c) (synced:d) (synced:e) (synced:f) (synced:g)\ta=ok b=ok c=ok d=ok e=ok f=ok g=ok (g's file: g/dst)"},
		{"mid-run, from the committed results", "a b c d", nestTree{
			"a/f": nest5000, "b/f": nest5000, "c/f": nest5000, "d/e/f": nest5000,
			"e/g/f": nest5000, "src-f": nest5000, "src-g": nest5000},
			"(synced:a) (synced:b) (synced:c) (synced:d)\ta=ok b=ok c=ok d=ok e=there f=there g=there (g's file: src-g)"},
		{"b's file lost after its fsync", "a b", nestTree{"a/f": nest5000, "src-f": nest5000, "src-g": nest5000},
			"(synced:a) (synced:b) lost:b\ta=ok b=LOST c=early d=early e=early f=there g=there (g's file: src-g)"},
		{"b's data changed", "b", nestTree{"b/f": "wrong", "src-f": nest5000, "src-g": nest5000},
			"(synced:b) lost:b\ta=early b=LOST c=early d=early e=early f=there g=there (g's file: src-g)"},
		{"c's name lost (the directory fsync covered it)", "a b c", nestTree{"a/f": nest5000, "b/f": nest5000, "src-f": nest5000, "src-g": nest5000},
			"(synced:a) (synced:b) (synced:c) lost:c\ta=ok b=ok c=LOST d=early e=early f=there g=there (g's file: src-g)"},
		{"f back at its old name after its fsync", "a b c d e f", nestTree{
			"a/f": nest5000, "b/f": nest5000, "c/f": nest5000, "d/e/f": nest5000,
			"e/g/f": nest5000, "src-f": nest5000, "g/dst": nest5000},
			"(synced:a) (synced:b) (synced:c) (synced:d) (synced:e) (synced:f) lost:f\ta=ok b=ok c=ok d=ok e=ok f=LOST g=there (g's file: g/dst)"},
		{"f's rename not due yet, source there", "", nestTree{"src-f": nest5000, "src-g": nest5000},
			"none\ta=early b=early c=early d=early e=early f=there g=there (g's file: src-g)"},
		{"g gone from both names after its fsync", "f g", nestTree{"f/dst": nest5000},
			"(synced:f) (synced:g) lost:g\ta=early b=early c=early d=early e=early f=ok g=LOST (g's file: nowhere)"},
		{"an empty tree: all gone before any fsync", "a", nil,
			"(synced:a) lost:a\ta=LOST b=early c=early d=early e=early f=early g=early (g's file: nowhere)"},
	}
	for _, c := range cases {
		t.Setenv("NEST_DONE", c.done)
		if got, err := nestCheck(c.tr.write(t)); err != nil {
			t.Fatal(c.name, err)
		} else if got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
}
