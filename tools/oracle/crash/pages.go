package main

// The pages workload: unsynced writes whose order on disk is in question.
//
//	ow   8 pages of 'o', durable. Pages 1..6 are overwritten, one write
//	     each, in order, with 'A'..'F'.
//	ap   1 page of 'a', durable. Six one-page appends follow, 'A'..'F'.
//	tw   8 pages of 't', durable. One write of 3 pages of 'W' at page 2.
//	c1   created, written, renamed to r1; then c2 is created. No directory
//	     fsync.
//
// check prints the shapes, space-separated ("none" for none), then a tab
// and the tree itself, one letter per page: "ow=oABCDEFo ap=aABC
// tw=ttWWWttt names=r1,c2" ("0" a page of zeros, "?" anything else, "~" a
// short page).
//
//	overwrite-reorder  a later overwrite of ow is on disk, an earlier one not
//	append-hole        ap's size covers a later append whose data is there,
//	                   and an earlier append reads as something else (the
//	                   state disk.holes produces in an appended range)
//	append-not-data    ap's size covers a page that is neither its append's
//	                   data nor absent (zeros or garbage inside the size)
//	append-not-prefix  ap's appended pages present are not a prefix
//	write-torn         tw's one 3-page write is on disk in part
//	dir-reorder        c2 (created last) is there, and neither c1 nor r1 is
//	dir-rename-split   c1 and r1 both exist, or r1 is there without its data
//	synced-lost        something fsynced before the workload is gone or changed
//
// and, in brackets, how far the crash point had got: "(some overwrites)",
// "(some appends)", "(names)" (r1 or c2 exists): rows that must not be
// empty for the shapes above to mean anything.

import (
	"bytes"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"
)

func pagesPrep(d string) error {
	for _, f := range []struct {
		name string
		data []byte
	}{{"ow", fill('o', 8)}, {"ap", fill('a', 1)}, {"tw", fill('t', 8)}, {"other", []byte("-")}} {
		if err := durable(d+"/"+f.name, f.data); err != nil {
			return err
		}
	}
	if err := fsyncPath(d); err != nil {
		return err
	}
	syncAll()
	return nil
}

func pagesRun(d, mode string, settle time.Duration) error {
	ow, err := os.OpenFile(d+"/ow", os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	ap, err := os.OpenFile(d+"/ap", os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		return err
	}
	tw, err := os.OpenFile(d+"/tw", os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	for i := range 6 {
		if _, err := ow.WriteAt(fill('A'+byte(i), 1), int64(1+i)*page); err != nil {
			return err
		}
	}
	for i := range 6 {
		if _, err := ap.Write(fill('A'+byte(i), 1)); err != nil {
			return err
		}
	}
	if _, err := tw.WriteAt(fill('W', 3), 2*page); err != nil {
		return err
	}
	c1, err := os.OpenFile(d+"/c1", os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	c1.Write(bytes.Repeat([]byte("c"), 100))
	c1.Close()
	if err := os.Rename(d+"/c1", d+"/r1"); err != nil {
		return err
	}
	c2, err := os.OpenFile(d+"/c2", os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	c2.Close()
	switch mode {
	case "commit":
		o, err := os.OpenFile(d+"/other", os.O_WRONLY, 0)
		if err != nil {
			return err
		}
		o.Write([]byte("+"))
		if err := o.Sync(); err != nil {
			return err
		}
		o.Close()
	case "range":
		// Later pages first, each given time to reach the device.
		for _, p := range []int64{6, 4, 2, 5, 3, 1} {
			if err := startWriteback(ow, p, 1); err != nil {
				return err
			}
			if err := startWriteback(ap, p, 1); err != nil {
				return err
			}
			time.Sleep(300 * time.Millisecond)
		}
		if err := startWriteback(tw, 4, 1); err != nil {
			return err
		}
		time.Sleep(300 * time.Millisecond)
		if err := startWriteback(tw, 2, 2); err != nil {
			return err
		}
	}
	// The flusher takes the rest (the script sets it to a second), and
	// every file system's periodic commit comes round (ext4's is 5s,
	// btrfs's 30s).
	time.Sleep(settle)
	for _, f := range []*os.File{ow, ap, tw} {
		f.Close()
	}
	return nil
}

func pagesCheck(d string) (string, error) {
	shapes := shapeSet{}
	ow, ap, tw := readFile(d+"/ow"), readFile(d+"/ap"), readFile(d+"/tw")
	if ow == nil || ap == nil || tw == nil || len(ow) != 8*page || len(tw) != 8*page || len(ap) < page {
		shapes.add("synced-lost")
	} else {
		if !bytes.Equal(ow[:page], fill('o', 1)) || !bytes.Equal(ow[7*page:], fill('o', 1)) || !bytes.Equal(ap[:page], fill('a', 1)) ||
			!bytes.Equal(tw[:2*page], fill('t', 2)) || !bytes.Equal(tw[5*page:], fill('t', 3)) {
			shapes.add("synced-lost")
		}
		var isNew []bool
		for i := range 6 {
			pg := ow[(1+i)*page : (2+i)*page]
			isNew = append(isNew, bytes.Equal(pg, fill('A'+byte(i), 1)))
			if !isNew[i] && !bytes.Equal(pg, fill('o', 1)) {
				shapes.add("synced-lost") // neither old nor new
			}
		}
		if laterBeforeEarlier(isNew) {
			shapes.add("overwrite-reorder")
		}
		// What the crash point had reached (not shapes of interest: they
		// show the points fall inside the workload's writeback).
		if slices.Contains(isNew, true) && slices.Contains(isNew, false) {
			shapes.add("(some overwrites)")
		}
		pages := (len(ap)+page-1)/page - 1 // appended pages inside the size
		var there []bool
		for i := range pages {
			lo, hi := (1+i)*page, min((2+i)*page, len(ap))
			there = append(there, bytes.Equal(ap[lo:hi], fill('A'+byte(i), 1)))
			if !there[i] {
				shapes.add("append-not-data")
			}
		}
		if laterBeforeEarlier(there) {
			shapes.add("append-hole")
		}
		// A prefix: every page present comes before every page absent.
		if slices.Contains(there, false) && slices.Index(there, false) < lastIndex(there, true) {
			shapes.add("append-not-prefix")
		}
		if 0 < pages && pages < 6 {
			shapes.add("(some appends)")
		}
		var w []bool
		for i := range 3 {
			w = append(w, bytes.Equal(tw[(2+i)*page:(3+i)*page], fill('W', 1)))
		}
		if slices.Contains(w, true) && slices.Contains(w, false) {
			shapes.add("write-torn")
		}
	}
	c1, r1, c2 := exists(d+"/c1"), exists(d+"/r1"), exists(d+"/c2")
	if r1 || c2 {
		shapes.add("(names)")
	}
	if c2 && !c1 && !r1 {
		shapes.add("dir-reorder")
	}
	if c1 && r1 {
		shapes.add("dir-rename-split")
	}
	var names []string
	for _, n := range []struct {
		name  string
		there bool
	}{{"c1", c1}, {"r1", r1}, {"c2", c2}} {
		if n.there {
			names = append(names, n.name)
		}
	}
	return fmt.Sprintf("%s\tow=%s ap=%s tw=%s names=%s", shapes, letters(ow), letters(ap), letters(tw), strings.Join(names, ",")), nil
}

func lastIndex(xs []bool, v bool) int {
	for i := len(xs) - 1; i >= 0; i-- {
		if xs[i] == v {
			return i
		}
	}
	return -1
}
