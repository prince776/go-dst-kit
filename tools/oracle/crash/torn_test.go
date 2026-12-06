package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// tornTree writes a recovered torn tree: big, frag, grow and huge as one
// letter per page ("-" for absent, "~" a short page at the end, "?" a
// page mixing contents).
type tornTree struct {
	big, frag, grow, huge string
	unreadable            []string
}

func tornPages(s string) []byte {
	var b []byte
	for _, c := range []byte(s) {
		switch c {
		case '0':
			b = append(b, make([]byte, page)...)
		case '?':
			pg := bytes.Repeat([]byte{'x'}, page)
			pg[0] = 'y'
			b = append(b, pg...)
		case '~':
			b = append(b, bytes.Repeat([]byte{'z'}, 100)...)
		default:
			b = append(b, bytes.Repeat([]byte{c}, page)...)
		}
	}
	return b
}

func (tr tornTree) write(t *testing.T) string {
	d := t.TempDir()
	for name, s := range map[string]string{"big": tr.big, "frag": tr.frag, "grow": tr.grow, "huge": tr.huge} {
		if s == "-" {
			continue
		}
		if err := os.WriteFile(filepath.Join(d, name), tornPages(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, n := range tr.unreadable {
		if err := os.Chmod(filepath.Join(d, n), 0); err != nil {
			t.Fatal(err)
		}
	}
	return d
}

func rep(c byte, n int) string { return string(bytes.Repeat([]byte{c}, n)) }

// Checks: each torn shape fires on a tree that has it, and only there:
// the clean before- and after-states show none.
// Fails if: a shape's condition is dropped or widened, or the tree's
// run-length format changes.
func TestTornShapes(t *testing.T) {
	big, frag, grow, huge := rep('t', tornBig), rep('f', tornFrag), "g", "h"
	afterBig, afterFrag := rep('W', tornBig), rep('F', tornFrag)
	afterGrow := "g" + rep('G', tornGrow)
	afterHuge := "h" + rep('H', tornHuge)
	cases := []struct {
		name string
		tr   tornTree
		want string
	}{
		{"before", tornTree{big, frag, grow, huge, nil},
			"none\tbig=t*1024 frag=f*16 grow=g huge=h"},
		{"after", tornTree{afterBig, afterFrag, afterGrow, afterHuge, nil},
			"none\tbig=W*1024 frag=F*16 grow=gG*512 huge=hH*12288"},
		{"torn-overwrite", tornTree{rep('W', 600) + rep('t', 424), frag, grow, huge, nil},
			"torn-overwrite\tbig=W*600t*424 frag=f*16 grow=g huge=h"},
		{"torn-overwrite-not-prefix", tornTree{rep('t', 3) + rep('W', 5) + rep('t', 1016), frag, grow, huge, nil},
			"torn-overwrite torn-overwrite-not-prefix\tbig=t*3W*5t*1016 frag=f*16 grow=g huge=h"},
		{"torn-overwrite frag", tornTree{big, rep('F', 3) + rep('f', 13), grow, huge, nil},
			"torn-overwrite\tbig=t*1024 frag=F*3f*13 grow=g huge=h"},
		{"zeros in an overwrite", tornTree{rep('t', 3) + "0" + rep('t', 1020), frag, grow, huge, nil},
			"synced-lost\tbig=t*30t*1020 frag=f*16 grow=g huge=h"},
		{"tear inside a page", tornTree{rep('t', 3) + "?" + rep('t', 1020), frag, grow, huge, nil},
			"torn-in-page\tbig=t*3?t*1020 frag=f*16 grow=g huge=h"},
		{"torn-append", tornTree{big, frag, "g" + rep('G', 100), huge, nil},
			"torn-append\tbig=t*1024 frag=f*16 grow=gG*100 huge=h"},
		{"torn-append mid page", tornTree{big, frag, "g" + rep('G', 100) + "~", huge, nil},
			"torn-append torn-append-mid-page torn-append-not-data\tbig=t*1024 frag=f*16 grow=gG*100~ huge=h"},
		{"torn-append zeros", tornTree{big, frag, "g" + rep('G', 10) + rep('0', 5), huge, nil},
			"torn-append torn-append-not-data\tbig=t*1024 frag=f*16 grow=gG*100*5 huge=h"},
		{"torn-append torn page", tornTree{big, frag, "g" + rep('G', 10) + "??", huge, nil},
			"torn-append torn-append-not-data torn-in-page\tbig=t*1024 frag=f*16 grow=gG*10?*2 huge=h"},
		{"torn-append huge", tornTree{big, frag, grow, "h" + rep('H', 1000), nil},
			"torn-append\tbig=t*1024 frag=f*16 grow=g huge=hH*1000"},
		{"synced-lost: big gone", tornTree{"-", frag, grow, huge, nil},
			"synced-lost\tbig=- frag=f*16 grow=g huge=h"},
		{"synced-lost: big short", tornTree{rep('t', 1023), frag, grow, huge, nil},
			"synced-lost\tbig=t*1023 frag=f*16 grow=g huge=h"},
		{"synced-lost: big unreadable", tornTree{big, frag, grow, huge, []string{"big"}},
			"synced-lost\tbig=- frag=f*16 grow=g huge=h"},
		{"synced-lost: grow's first page changed", tornTree{big, frag, "X", huge, nil},
			"synced-lost\tbig=t*1024 frag=f*16 grow=X huge=h"},
		{"synced-lost: huge empty", tornTree{big, frag, grow, "", nil},
			"synced-lost\tbig=t*1024 frag=f*16 grow=g huge=(empty)"},
	}
	for _, c := range cases {
		if len(c.tr.unreadable) > 0 && os.Geteuid() == 0 {
			t.Skip(c.name + ": root reads a mode-0 file")
		}
		if got, err := tornCheck(c.tr.write(t)); err != nil {
			t.Fatal(c.name, err)
		} else if got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
}
