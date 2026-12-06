package main

// The torn workload: single writes of many pages, unsynced. Can a crash
// leave one write in part, and in what part?
//
//	big   1024 pages of 't'; run overwrites all of it with one 4 MiB write
//	      of 'W'. Writeback cuts it into several block writes.
//	frag  16 pages of 'f', allocated one page at a time between pages of
//	      another file (each fsynced), so its blocks are not contiguous;
//	      run overwrites it with one 16-page write of 'F'.
//	grow  1 page of 'g'; run appends 512 pages of 'G' in one write.
//	huge  1 page of 'h'; run appends 12288 pages (48 MiB) of 'H' in one
//	      write: more than writeback takes in one pass.
//
// check prints the shapes, space-separated ("none" for none), a tab, and
// the tree: each file as runs of one letter per 4K page ("t*600W*424";
// "0" a page of zeros, "?" a page mixing contents, "~" a short page).
//
//	torn-overwrite           big or frag is new in part (old and new pages)
//	torn-overwrite-not-prefix  ... and the new pages aren't a prefix
//	torn-append              grow's or huge's size covers part of the
//	                         appended pages
//	torn-append-not-data     inside that size a page that isn't the
//	                         append's data
//	torn-in-page             a page holding old and new bytes (a tear
//	                         inside a page: below the file system's unit)
//	torn-append-mid-page     that size isn't a whole number of pages
//	synced-lost              something fsynced before the workload changed

import (
	"bytes"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"
)

const (
	tornBig, tornFrag, tornGrow, tornHuge = 1024, 16, 512, 12288
)

func tornPrep(d string) error {
	if err := durable(d+"/big", fill('t', tornBig)); err != nil {
		return err
	}
	if err := durable(d+"/grow", fill('g', 1)); err != nil {
		return err
	}
	if err := durable(d+"/huge", fill('h', 1)); err != nil {
		return err
	}
	frag, err := os.OpenFile(d+"/frag", os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	filler, err := os.OpenFile(d+"/filler", os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	for range tornFrag {
		for _, f := range []struct {
			file *os.File
			c    byte
		}{{frag, 'f'}, {filler, '-'}} {
			if _, err := f.file.Write(fill(f.c, 1)); err != nil {
				return err
			}
			if err := f.file.Sync(); err != nil {
				return err
			}
		}
	}
	if err := frag.Close(); err != nil {
		return err
	}
	if err := filler.Close(); err != nil {
		return err
	}
	if err := durable(d+"/other", []byte("-")); err != nil {
		return err
	}
	if err := fsyncPath(d); err != nil {
		return err
	}
	syncAll()
	return nil
}

func tornRun(d, mode string, settle time.Duration) error {
	big, err := os.OpenFile(d+"/big", os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	frag, err := os.OpenFile(d+"/frag", os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	grow, err := os.OpenFile(d+"/grow", os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		return err
	}
	if _, err := big.WriteAt(fill('W', tornBig), 0); err != nil {
		return err
	}
	if _, err := frag.WriteAt(fill('F', tornFrag), 0); err != nil {
		return err
	}
	if _, err := grow.Write(fill('G', tornGrow)); err != nil {
		return err
	}
	huge, err := os.OpenFile(d+"/huge", os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		return err
	}
	if n, err := huge.Write(fill('H', tornHuge)); err != nil {
		return err
	} else if n != tornHuge*page {
		return fmt.Errorf("torn: the 48 MiB append was a short write")
	}
	if mode == "commit" {
		o, err := os.OpenFile(d+"/other", os.O_WRONLY, 0)
		if err != nil {
			return err
		}
		o.Write([]byte("+"))
		if err := o.Sync(); err != nil {
			return err
		}
		o.Close()
	}
	if mode == "range" {
		if err := startWriteback(big, tornBig/2, tornBig/2); err != nil {
			return err
		}
		if err := startWriteback(grow, 1+tornGrow/2, tornGrow/2); err != nil {
			return err
		}
		if err := startWriteback(frag, tornFrag/2, tornFrag/2); err != nil {
			return err
		}
		time.Sleep(time.Second)
	}
	time.Sleep(settle)
	for _, f := range []*os.File{big, frag, grow, huge} {
		f.Close()
	}
	return nil
}

func tornCheck(d string) (string, error) {
	shapes := shapeSet{}
	var tree []string
	for _, f := range []struct {
		name     string
		old, new byte
		pages    int
	}{{"big", 't', 'W', tornBig}, {"frag", 'f', 'F', tornFrag}} {
		data := readFile(d + "/" + f.name)
		if data == nil || len(data) != f.pages*page {
			shapes.add("synced-lost")
			tree = append(tree, f.name+"="+runs(letters(data)))
			continue
		}
		p := letters(data)
		tree = append(tree, f.name+"="+runs(p))
		var isnew []bool
		alien := false
		for i := 0; i < len(p); i++ {
			isnew = append(isnew, p[i] == f.new)
			if p[i] != f.old && p[i] != f.new {
				alien = true
			}
		}
		if alien {
			if strings.Contains(p, "?") {
				shapes.add("torn-in-page")
			} else {
				shapes.add("synced-lost")
			}
		}
		if slices.Contains(isnew, true) && slices.Contains(isnew, false) {
			shapes.add("torn-overwrite")
			// A prefix: every new page comes before every old one.
			if slices.Index(isnew, false) < lastIndex(isnew, true) {
				shapes.add("torn-overwrite-not-prefix")
			}
		}
	}
	for _, f := range []struct {
		name     string
		old, new byte
		pages    int
	}{{"grow", 'g', 'G', tornGrow}, {"huge", 'h', 'H', tornHuge}} {
		data := readFile(d + "/" + f.name)
		if data == nil || len(data) < page || !bytes.Equal(data[:page], fill(f.old, 1)) {
			shapes.add("synced-lost")
			tree = append(tree, f.name+"="+runs(letters(data)))
			continue
		}
		p := letters(data)
		tree = append(tree, f.name+"="+runs(p))
		if len(data)%page != 0 {
			shapes.add("torn-append-mid-page")
		}
		if page < len(data) && len(data) < (1+f.pages)*page {
			shapes.add("torn-append")
		}
		var notData bool
		for i := 1; i < len(p); i++ {
			if p[i] != f.new {
				notData = true
			}
		}
		if notData {
			shapes.add("torn-append-not-data")
			if strings.Contains(p[1:], "?") {
				shapes.add("torn-in-page")
			}
		}
	}
	return shapes.String() + "\t" + strings.Join(tree, " "), nil
}
