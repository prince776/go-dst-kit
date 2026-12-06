package main

// The nest workload: an fsync of a file, or of a directory, inside
// directories made just before and never fsynced themselves. Does the
// fsync keep the new ancestors, or can a crash drop one and with it what
// was fsynced?
//
// prep makes two durable files, src-f and src-g. run makes, one scenario
// after another, each in a directory of its own under DIR (which is never
// fsynced), and marks the log after each scenario's last fsync:
//
//	a  mkdir a; create a/f; fsync(a); write a/f; fsync(a/f)
//	b  mkdir b; create b/f; write; fsync(b/f)            (the file only)
//	c  mkdir c; create c/f; write; fsync(c)              (the directory only)
//	d  mkdir d; mkdir d/e; create d/e/f; write; fsync(d/e/f)
//	e  mkdir e; mkdir e/g; create e/g/f; fsync(e/g)
//	f  mkdir f; rename src-f to f/dst; fsync(f)
//	g  mkdir g; rename src-g to g/dst; fsync(g/dst)
//
// check prints the shapes, a tab, and each scenario's state: "ok" (what
// the fsync covered is there), "LOST" (it isn't, though the fsync had
// returned), "early" (it isn't, and the fsync hadn't returned), "there"
// (it is, before the fsync returned).
//
//	lost:X       scenario X's fsync had returned and what it covered is
//	             gone: a, b, d: the file, by its name, with its data;
//	             c, e: the directory and the name in it; f, g: the
//	             renamed file, under its new name or its old one, with
//	             its data
//	(synced:X)   a crash point after X's fsync (the row that must not be
//	             empty for lost:X to mean anything)

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"
)

var nestData = bytes.Repeat([]byte("n"), 5000)

var nestScenarios = []string{"a", "b", "c", "d", "e", "f", "g"}

// nestCreate makes a file with data (an empty file for none), fsynced if
// sync.
func nestCreate(path string, data []byte, sync bool) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if len(data) > 0 {
		if _, err := f.Write(data); err != nil {
			f.Close()
			return err
		}
	}
	if sync {
		if err := f.Sync(); err != nil {
			f.Close()
			return err
		}
	}
	return f.Close()
}

// nestMark marks the dm-log-writes log: scenario X's fsync has returned.
func nestMark(name string) error {
	return exec.Command("dmsetup", "message", "oracle-log", "0", "mark", name).Run()
}

func nestPrep(d string) error {
	for _, name := range []string{"src-f", "src-g", "other"} {
		if err := nestCreate(d+"/"+name, nestData, true); err != nil {
			return err
		}
	}
	if err := fsyncPath(d); err != nil {
		return err
	}
	syncAll()
	return nil
}

func nestRun(d, _ string, _ time.Duration) error {
	if err := os.Mkdir(d+"/a", 0o755); err != nil {
		return err
	}
	if err := nestCreate(d+"/a/f", nil, false); err != nil {
		return err
	}
	if err := fsyncPath(d + "/a"); err != nil {
		return err
	}
	if err := nestCreate(d+"/a/f", nestData, true); err != nil {
		return err
	}
	if err := nestMark("nest-a"); err != nil {
		return err
	}

	if err := os.Mkdir(d+"/b", 0o755); err != nil {
		return err
	}
	if err := nestCreate(d+"/b/f", nestData, true); err != nil {
		return err
	}
	if err := nestMark("nest-b"); err != nil {
		return err
	}

	if err := os.Mkdir(d+"/c", 0o755); err != nil {
		return err
	}
	if err := nestCreate(d+"/c/f", nestData, false); err != nil {
		return err
	}
	if err := fsyncPath(d + "/c"); err != nil {
		return err
	}
	if err := nestMark("nest-c"); err != nil {
		return err
	}

	if err := os.Mkdir(d+"/d", 0o755); err != nil {
		return err
	}
	if err := os.Mkdir(d+"/d/e", 0o755); err != nil {
		return err
	}
	if err := nestCreate(d+"/d/e/f", nestData, true); err != nil {
		return err
	}
	if err := nestMark("nest-d"); err != nil {
		return err
	}

	if err := os.Mkdir(d+"/e", 0o755); err != nil {
		return err
	}
	if err := os.Mkdir(d+"/e/g", 0o755); err != nil {
		return err
	}
	if err := nestCreate(d+"/e/g/f", nil, false); err != nil {
		return err
	}
	if err := fsyncPath(d + "/e/g"); err != nil {
		return err
	}
	if err := nestMark("nest-e"); err != nil {
		return err
	}

	if err := os.Mkdir(d+"/f", 0o755); err != nil {
		return err
	}
	if err := os.Rename(d+"/src-f", d+"/f/dst"); err != nil {
		return err
	}
	if err := fsyncPath(d + "/f"); err != nil {
		return err
	}
	if err := nestMark("nest-f"); err != nil {
		return err
	}

	if err := os.Mkdir(d+"/g", 0o755); err != nil {
		return err
	}
	if err := os.Rename(d+"/src-g", d+"/g/dst"); err != nil {
		return err
	}
	if err := fsyncPath(d + "/g/dst"); err != nil {
		return err
	}
	if err := nestMark("nest-g"); err != nil {
		return err
	}
	return nil
}

// nestHas: the file is there (and has data, if data is given).
func nestHas(path string, data []byte) bool {
	got := readFile(path)
	if got == nil {
		return false
	}
	return data == nil || bytes.Equal(got, data)
}

func nestCheck(d string) (string, error) {
	done := strings.Fields(os.Getenv("NEST_DONE"))
	held := map[string]bool{
		"a": nestHas(d+"/a/f", nestData),
		"b": nestHas(d+"/b/f", nestData),
		"c": nestHas(d+"/c/f", nil),
		"d": nestHas(d+"/d/e/f", nestData),
		"e": nestHas(d+"/e/g/f", nil),
		"f": nestHas(d+"/f/dst", nestData) || nestHas(d+"/src-f", nestData),
		"g": nestHas(d+"/g/dst", nestData) || nestHas(d+"/src-g", nestData),
	}
	// A rename whose directory fsync returned must show the new name.
	if slices.Contains(done, "f") && !nestHas(d+"/f/dst", nestData) {
		held["f"] = false
	}
	var shapes, tree []string
	for _, s := range nestScenarios {
		if slices.Contains(done, s) {
			shapes = append(shapes, "(synced:"+s+")")
			if !held[s] {
				shapes = append(shapes, "lost:"+s)
			}
			if held[s] {
				tree = append(tree, s+"=ok")
			} else {
				tree = append(tree, s+"=LOST")
			}
		} else {
			if held[s] {
				tree = append(tree, s+"=there")
			} else {
				tree = append(tree, s+"=early")
			}
		}
	}
	where := "nowhere"
	if nestHas(d+"/g/dst", nil) {
		where = "g/dst"
	} else if nestHas(d+"/src-g", nil) {
		where = "src-g"
	}
	found := strings.Join(shapes, " ")
	if found == "" {
		found = "none"
	}
	return fmt.Sprintf("%s\t%s (g's file: %s)", found, strings.Join(tree, " "), where), nil
}
