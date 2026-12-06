package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// dirsTree writes a recovered dirs tree: the directories d1, d2, d3 (and
// d3/sub) and the files the case gives, with their contents.
type dirsTree struct {
	dirs  []string
	files map[string]string
}

func (tr dirsTree) write(t *testing.T) string {
	d := t.TempDir()
	for _, sub := range tr.dirs {
		if err := os.MkdirAll(filepath.Join(d, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for name, data := range tr.files {
		if err := os.WriteFile(filepath.Join(d, name), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return d
}

func hundred(c byte) string { return string(bytes.Repeat([]byte{c}, 100)) }

// Checks: each dirs shape fires on a tree that has it, and only there:
// the clean before- and after-states show none.
// Fails if: a shape's condition is dropped or widened.
func TestDirsShapes(t *testing.T) {
	d3 := []string{"d1", "d2", "d3"}
	withSub := []string{"d1", "d2", "d3", "d3/sub"}
	all := map[string]string{
		"d2/y": hundred('y'), "d3/z": hundred('z'), "d3/x2": hundred('x'),
		"d1/w": hundred('w'), "d2/v": hundred('v'),
	}
	cases := []struct {
		name string
		tr   dirsTree
		want string
	}{
		{"before", dirsTree{d3, nil},
			"none\t. . . . . . . | "},
		{"after", dirsTree{withSub, all},
			"none\tx y z sub mv w v | d2/y:100 d3/z:100 d3/x2:100 d1/w:100 d2/v:100"},
		{"only x, in d1", dirsTree{d3, map[string]string{"d1/x": hundred('x')}},
			"none\tx . . . . . . | d1/x:100"},
		{"y alone", dirsTree{d3, map[string]string{"d2/y": hundred('y')}},
			"dir-reorder dir-reorder-fsync\t. y . . . . . | d2/y:100"},
		{"z alone", dirsTree{d3, map[string]string{"d3/z": hundred('z')}},
			"dir-reorder\t. . z . . . . | d3/z:100"},
		{"w alone", dirsTree{d3, map[string]string{"d1/w": hundred('w')}},
			"dir-reorder dir-reorder-fsync\t. . . . . w . | d1/w:100"},
		{"v alone", dirsTree{d3, map[string]string{"d2/v": hundred('v')}},
			"dir-reorder\t. . . . . . v | d2/v:100"},
		{"y and w", dirsTree{d3, map[string]string{"d2/y": hundred('y'), "d1/w": hundred('w')}},
			"dir-reorder dir-reorder-fsync\t. y . . . w . | d2/y:100 d1/w:100"},
		{"rename split", dirsTree{withSub, map[string]string{
			"d1/x": hundred('x'), "d3/x2": hundred('x'), "d2/y": hundred('y'),
			"d3/z": hundred('z'), "d1/w": hundred('w'), "d2/v": hundred('v')}},
			"dir-rename-split\tx y z sub mv w v | d1/x:100 d2/y:100 d3/z:100 d3/x2:100 d1/w:100 d2/v:100"},
		{"y's data lost", dirsTree{withSub, map[string]string{
			"d2/y": hundred('y')[:50], "d3/z": hundred('z'), "d3/x2": hundred('x'),
			"d1/w": hundred('w'), "d2/v": hundred('v')}},
			"dir-data-lost\tx y z sub mv w v | d2/y:50 d3/z:100 d3/x2:100 d1/w:100 d2/v:100"},
		{"synced-lost: d2 gone", dirsTree{[]string{"d1", "d3"}, nil},
			"synced-lost\t-"},
	}
	for _, c := range cases {
		if got, err := dirsCheck(c.tr.write(t)); err != nil {
			t.Fatal(c.name, err)
		} else if got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
}
