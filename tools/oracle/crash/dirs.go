package main

// The dirs workload: directory changes in several directories, a few made
// durable by an fsync. Can a crash keep a later change and lose an
// earlier one?
//
// run makes, in order:
//
//	1 x    d1/x created (100 bytes of 'x'), no fsync
//	2 y    d2/y created and written, then the FILE y fsynced (not d2)
//	3 z    d3/z created, no fsync
//	4 sub  d3/sub made (mkdir), no fsync
//	5 mv   d1/x renamed to d3/x2, no fsync
//	6 w    d1/w created, then the DIRECTORY d1 fsynced (not the file)
//	7 v    d2/v created, no fsync
//
// natural leaves the rest to the file system's periodic commit; commit
// fsyncs a file elsewhere at the end (a journal commit of everything, on
// a file system with one journal).
//
// check prints the shapes, a tab, and the tree: which of the seven
// changes the recovered directories show ("x y z sub mv w v", "." for
// one not there; x counts as there in d1 or, renamed, in d3), then each
// name's data where it has any.
//
//	dir-reorder         a later change there, an earlier one not
//	dir-reorder-fsync   ... where the later one is y or w, made durable by
//	                    an fsync that wasn't of the earlier one's directory
//	dir-rename-split    x both in d1 and in d3
//	dir-data-lost       a name there whose fsynced data isn't (y, after
//	                    its fsync)
//	synced-lost         d1, d2 or d3 gone

import (
	"bytes"
	"fmt"
	"os"
	"strings"
	"time"
)

var dirsChanges = []string{"x", "y", "z", "sub", "mv", "w", "v"}

// dirsCreate makes a file with data, fsynced if sync.
func dirsCreate(path string, data []byte, sync bool) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if sync {
		if err := f.Sync(); err != nil {
			f.Close()
			return err
		}
	}
	return f.Close()
}

func dirsPrep(d string) error {
	for _, sub := range []string{"d1", "d2", "d3"} {
		if err := os.Mkdir(d+"/"+sub, 0o755); err != nil {
			return err
		}
		if err := fsyncPath(d + "/" + sub); err != nil {
			return err
		}
	}
	if err := dirsCreate(d+"/other", []byte("-"), true); err != nil {
		return err
	}
	if err := fsyncPath(d); err != nil {
		return err
	}
	syncAll()
	return nil
}

func dirsRun(d, mode string, settle time.Duration) error {
	if err := dirsCreate(d+"/d1/x", bytes.Repeat([]byte("x"), 100), false); err != nil {
		return err
	}
	if err := dirsCreate(d+"/d2/y", bytes.Repeat([]byte("y"), 100), true); err != nil {
		return err
	}
	if err := dirsCreate(d+"/d3/z", bytes.Repeat([]byte("z"), 100), false); err != nil {
		return err
	}
	if err := os.Mkdir(d+"/d3/sub", 0o755); err != nil {
		return err
	}
	if err := os.Rename(d+"/d1/x", d+"/d3/x2"); err != nil {
		return err
	}
	if err := dirsCreate(d+"/d1/w", bytes.Repeat([]byte("w"), 100), false); err != nil {
		return err
	}
	if err := fsyncPath(d + "/d1"); err != nil {
		return err
	}
	if err := dirsCreate(d+"/d2/v", bytes.Repeat([]byte("v"), 100), false); err != nil {
		return err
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
	time.Sleep(settle)
	return nil
}

func dirsCheck(d string) (string, error) {
	shapes := shapeSet{}
	if !isDir(d+"/d1") || !isDir(d+"/d2") || !isDir(d+"/d3") {
		return "synced-lost\t-", nil
	}
	inx, moved := exists(d+"/d1/x"), exists(d+"/d3/x2")
	there := map[string]bool{
		"x":   inx || moved,
		"y":   exists(d + "/d2/y"),
		"z":   exists(d + "/d3/z"),
		"sub": isDir(d + "/d3/sub"),
		"mv":  moved,
		"w":   exists(d + "/d1/w"),
		"v":   exists(d + "/d2/v"),
	}
	for j, later := range dirsChanges {
		if !there[later] {
			continue
		}
		earlierAll := true
		for _, c := range dirsChanges[:j] {
			if !there[c] {
				earlierAll = false
			}
		}
		if !earlierAll {
			shapes.add("dir-reorder")
			if later == "y" || later == "w" {
				shapes.add("dir-reorder-fsync")
			}
		}
	}
	if inx && moved {
		shapes.add("dir-rename-split")
	}
	var data []string
	for _, name := range []string{"d1/x", "d2/y", "d3/z", "d3/x2", "d1/w", "d2/v"} {
		if !exists(d + "/" + name) {
			continue
		}
		b, err := os.ReadFile(d + "/" + name)
		if err != nil {
			return "", err
		}
		data = append(data, fmt.Sprintf("%s:%d", name, len(b)))
		if name == "d2/y" && !bytes.Equal(b, bytes.Repeat([]byte("y"), 100)) {
			shapes.add("dir-data-lost")
		}
	}
	tree := make([]string, 0, len(dirsChanges))
	for _, c := range dirsChanges {
		if there[c] {
			tree = append(tree, c)
		} else {
			tree = append(tree, ".")
		}
	}
	return shapes.String() + "\t" + strings.Join(tree, " ") + " | " + strings.Join(data, " "), nil
}
