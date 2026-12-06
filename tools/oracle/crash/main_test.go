package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// tree writes a recovered tree: the durable state with the workload's
// changes as the case gives them.
type tree struct {
	ow, ap, tw string // one letter per page; "-" for absent
	names      []string
	apCut      int // bytes cut off the end of ap
	unreadable []string // files chmod 000: unreadable (EIO on a damaged file system)
}

func pages(s string) []byte {
	var b []byte
	for _, c := range []byte(s) {
		if c == '0' {
			c = 0
		}
		b = append(b, bytes.Repeat([]byte{c}, page)...)
	}
	return b
}

func (tr tree) write(t *testing.T) string {
	d := t.TempDir()
	for name, s := range map[string]string{"ow": tr.ow, "ap": tr.ap, "tw": tr.tw} {
		if s == "-" {
			continue
		}
		b := pages(s)
		if name == "ap" {
			b = b[:len(b)-tr.apCut]
		}
		if err := os.WriteFile(filepath.Join(d, name), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, n := range tr.names {
		os.WriteFile(filepath.Join(d, n), []byte("c"), 0o644)
	}
	for _, n := range tr.unreadable {
		if err := os.Chmod(filepath.Join(d, n), 0); err != nil {
			t.Fatal(err)
		}
	}
	return d
}

// Checks: each shape fires on a tree that has it, and only there: a
// clean before-state and a clean after-state show none.
// Fails if: a shape's condition is dropped or widened.
func TestCheckShapes(t *testing.T) {
	before := tree{ow: "oooooooo", ap: "a", tw: "tttttttt"}
	after := tree{ow: "oABCDEFo", ap: "aABCDEF", tw: "ttWWWttt", names: []string{"r1", "c2"}}
	cases := []struct {
		name string
		tr   tree
		want string
	}{
		{"before", before, "none\tow=oooooooo ap=a tw=tttttttt names="},
		{"after", after, "(names)\tow=oABCDEFo ap=aABCDEF tw=ttWWWttt names=r1,c2"},
		{"overwrite-reorder", tree{ow: "ooBooooo", ap: "a", tw: "tttttttt"}, "(some overwrites) overwrite-reorder\tow=ooBooooo ap=a tw=tttttttt names="},
		{"append-hole", tree{ow: "oooooooo", ap: "a0B", tw: "tttttttt"}, "(some appends) append-hole append-not-data append-not-prefix\tow=oooooooo ap=a0B tw=tttttttt names="},
		{"append-not-data", tree{ow: "oooooooo", ap: "aA0", tw: "tttttttt"}, "(some appends) append-not-data\tow=oooooooo ap=aA0 tw=tttttttt names="},
		{"short append", tree{ow: "oooooooo", ap: "aAB", tw: "tttttttt", apCut: 100}, "(some appends) append-not-data\tow=oooooooo ap=aA~ tw=tttttttt names="},
		{"write-torn", tree{ow: "oooooooo", ap: "a", tw: "ttWtWttt"}, "write-torn\tow=oooooooo ap=a tw=ttWtWttt names="},
		{"dir-reorder", tree{ow: "oooooooo", ap: "a", tw: "tttttttt", names: []string{"c2"}}, "(names) dir-reorder\tow=oooooooo ap=a tw=tttttttt names=c2"},
		{"dir-rename-split", tree{ow: "oooooooo", ap: "a", tw: "tttttttt", names: []string{"c1", "r1"}}, "(names) dir-rename-split\tow=oooooooo ap=a tw=tttttttt names=c1,r1"},
		{"synced-lost: missing", tree{ow: "-", ap: "a", tw: "tttttttt"}, "synced-lost\tow=- ap=a tw=tttttttt names="},
		{"synced-lost: changed", tree{ow: "oooooooo", ap: "a", tw: "0ttttttt"}, "synced-lost\tow=oooooooo ap=a tw=0ttttttt names="},
		{"synced-lost: neither", tree{ow: "oA0ooooo", ap: "a", tw: "tttttttt"}, "(some overwrites) synced-lost\tow=oA0ooooo ap=a tw=tttttttt names="},
		{"synced-lost: unreadable", tree{ow: "oooooooo", ap: "a", tw: "tttttttt", unreadable: []string{"ow"}}, "synced-lost\tow=- ap=a tw=tttttttt names="},
	}
	for _, c := range cases {
		if len(c.tr.unreadable) > 0 && os.Geteuid() == 0 {
			t.Skip(c.name + ": root reads a mode-0 file")
		}
		if got := check(c.tr.write(t)); got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
}

// Checks: the table counts crash points per configuration and shape, in
// first-seen column order, with "-" for none, bracketed rows as one shape.
// Fails if: a count, the column order or a bracketed shape's split is off.
func TestTable(t *testing.T) {
	p := filepath.Join(t.TempDir(), "points.tsv")
	os.WriteFile(p, []byte("ext4 (natural)\tnatural\t1\tnone\tx\n"+
		"xfs\trange\t2\t(some overwrites) write-torn\tx\n"+
		"xfs\trange\t3\twrite-torn\tx\n"+
		"ext4 (natural)\tnatural\t4\tmount-failed\t-\n"), 0o644)
	var out strings.Builder
	if err := table(p, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"| shape | ext4 (natural) (natural) | xfs (range) |\n|---|---|---|\n| crash points checked | 2 | 2 |\n| (some overwrites) | - | 1 |\n",
		"| write-torn | - | 2 |\n",
		"| mount-failed | 1 | - |\n",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("table lacks %q:\n%s", want, out.String())
		}
	}
}
