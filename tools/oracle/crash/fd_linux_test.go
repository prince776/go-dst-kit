//go:build linux

package main

import (
	"os"
	"testing"
)

// countOpenFiles is the number of file descriptors this process holds
// (Linux /proc/self/fd).
func countOpenFiles(t *testing.T) int {
	d, err := os.Open("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	names, err := d.Readdirnames(-1)
	d.Close()
	if err != nil {
		t.Fatal(err)
	}
	return len(names)
}

// Checks: the checks close everything they open — the recovered trees on
// the check mount must not stay busy when run.sh unmounts it.
// Fails if: a check path leaves a descriptor open (the oracle's umount
// then races the checker: EBUSY).
func TestCheckLeavesNoOpenFiles(t *testing.T) {
	pt := tree{ow: "oABCDEFo", ap: "aABCDEF", tw: "ttWWWttt", names: []string{"r1", "c2"}}
	before := countOpenFiles(t)
	for range 50 {
		for _, check := range []struct {
			name string
			run  func() error
		}{
			{"pages", func() error { _, err := pagesCheck(pt.write(t)); return err }},
			{"pages: unreadable", func() error {
				_, err := pagesCheck((tree{ow: "oooooooo", ap: "a", tw: "tttttttt", unreadable: []string{"ow"}}).write(t))
				return err
			}},
			{"torn", func() error {
				_, err := tornCheck(tornTree{rep('W', 600) + rep('t', 424), rep('f', 16), "g" + rep('G', 100), "h", nil}.write(t))
				return err
			}},
			{"dirs", func() error {
				_, err := dirsCheck(dirsTree{[]string{"d1", "d2", "d3", "d3/sub"}, map[string]string{"d2/y": hundred('y'), "d3/x2": hundred('x')}}.write(t))
				return err
			}},
			{"nest", func() error {
				_, err := nestCheck(nestTree{"a/f": nest5000, "g/dst": nest5000}.write(t))
				return err
			}},
		} {
			if err := check.run(); err != nil {
				t.Fatal(check.name, err)
			}
		}
	}
	if after := countOpenFiles(t); after != before {
		t.Errorf("open files: before %d, after %d", before, after)
	}
}
