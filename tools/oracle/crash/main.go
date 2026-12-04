// Command crash is the real-crash oracle's program: run.sh drives it as
// root on a Linux runner, a single static binary built in the job.
//
//	crash workload prep|run DIR natural|range|commit [SETTLE_SECONDS]
//	crash check DIR
//	crash table POINTS.tsv
//
// workload makes the files whose order on disk is in question, on a file
// system mounted over dm-log-writes. prep makes the durable starting state
// (everything fsynced). run makes the unsynced changes, in program order:
//
//	ow   8 pages of 'o', durable. Pages 1..6 are overwritten, one write
//	     each, in order, with 'A'..'F'.
//	ap   1 page of 'a', durable. Six one-page appends follow, 'A'..'F'.
//	tw   8 pages of 't', durable. One write of 3 pages of 'W' at page 2.
//	c1   created, written, renamed to r1; then c2 is created. No directory
//	     fsync.
//
// natural leaves writeback to the kernel's flusher. commit fsyncs another
// file straight after the writes, which makes a journalling file system
// commit while the workload's data is still in the page cache (run.sh
// slows the flusher for it): where the file system lets a size reach the
// disk before the data it covers, this shows it. range asks for writeback
// of the later pages first (sync_file_range, which starts writeback of a
// range and makes nothing durable): a legal request that gives the file
// system the chance to put a later page on disk before an earlier one.
//
// check classifies one recovered tree: which crash shapes it shows. It
// prints the shapes, space-separated ("none" for none), then a tab and the
// tree itself, one letter per page: "ow=oABCDEFo ap=aABC tw=ttWWWttt
// names=r1,c2" ("0" a page of zeros, "?" anything else, "~" a short page).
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
//
// table turns run.sh's points.tsv into the result's Markdown table.
package main

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const page = 4096

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	var err error
	switch os.Args[1] {
	case "workload":
		if len(os.Args) < 5 {
			usage()
		}
		settle := 35 * time.Second
		if len(os.Args) > 5 {
			s, perr := strconv.ParseFloat(os.Args[5], 64)
			if perr != nil {
				usage()
			}
			settle = time.Duration(s * float64(time.Second))
		}
		err = workload(os.Args[2], os.Args[3], os.Args[4], settle)
	case "check":
		if len(os.Args) != 3 {
			usage()
		}
		var line string
		line, err = check(os.Args[2])
		if err == nil {
			fmt.Println(line)
		}
	case "table":
		if len(os.Args) != 3 {
			usage()
		}
		err = table(os.Args[2], os.Stdout)
	default:
		usage()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "crash:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: crash workload prep|run DIR natural|range|commit [SETTLE_SECONDS]\n       crash check DIR\n       crash table POINTS.tsv")
	os.Exit(2)
}

func fill(b byte, pages int) []byte { return bytes.Repeat([]byte{b}, pages*page) }

// durable writes a file and fsyncs it.
func durable(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func workload(what, d, mode string, settle time.Duration) error {
	if what == "prep" {
		for _, f := range []struct {
			name string
			data []byte
		}{{"ow", fill('o', 8)}, {"ap", fill('a', 1)}, {"tw", fill('t', 8)}, {"other", []byte("-")}} {
			if err := durable(d+"/"+f.name, f.data); err != nil {
				return err
			}
		}
		dir, err := os.Open(d)
		if err != nil {
			return err
		}
		if err := dir.Sync(); err != nil {
			return err
		}
		dir.Close()
		syncAll()
		return nil
	}
	if what != "run" {
		return fmt.Errorf("workload: %q is neither prep nor run", what)
	}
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

// readFile is the file's contents, or nil if it doesn't exist.
func readFile(name string) ([]byte, error) {
	b, err := os.ReadFile(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err == nil && b == nil {
		b = []byte{}
	}
	return b, err
}

func exists(name string) bool {
	_, err := os.Stat(name)
	return err == nil
}

func check(d string) (string, error) {
	shapes := map[string]bool{}
	ow, err := readFile(d + "/ow")
	if err != nil {
		return "", err
	}
	ap, err := readFile(d + "/ap")
	if err != nil {
		return "", err
	}
	tw, err := readFile(d + "/tw")
	if err != nil {
		return "", err
	}
	if ow == nil || ap == nil || tw == nil || len(ow) != 8*page || len(tw) != 8*page || len(ap) < page {
		shapes["synced-lost"] = true
	} else {
		if !bytes.Equal(ow[:page], fill('o', 1)) || !bytes.Equal(ow[7*page:], fill('o', 1)) || !bytes.Equal(ap[:page], fill('a', 1)) ||
			!bytes.Equal(tw[:2*page], fill('t', 2)) || !bytes.Equal(tw[5*page:], fill('t', 3)) {
			shapes["synced-lost"] = true
		}
		var isNew []bool
		for i := range 6 {
			pg := ow[(1+i)*page : (2+i)*page]
			isNew = append(isNew, bytes.Equal(pg, fill('A'+byte(i), 1)))
			if !isNew[i] && !bytes.Equal(pg, fill('o', 1)) {
				shapes["synced-lost"] = true // neither old nor new
			}
		}
		if laterBeforeEarlier(isNew) {
			shapes["overwrite-reorder"] = true
		}
		// What the crash point had reached (not shapes of interest: they
		// show the points fall inside the workload's writeback).
		if slices.Contains(isNew, true) && slices.Contains(isNew, false) {
			shapes["(some overwrites)"] = true
		}
		pages := (len(ap)+page-1)/page - 1 // appended pages inside the size
		var there []bool
		for i := range pages {
			lo, hi := (1+i)*page, min((2+i)*page, len(ap))
			there = append(there, bytes.Equal(ap[lo:hi], fill('A'+byte(i), 1)))
			if !there[i] {
				shapes["append-not-data"] = true
			}
		}
		if laterBeforeEarlier(there) {
			shapes["append-hole"] = true
		}
		// A prefix: every page present comes before every page absent.
		if slices.Contains(there, false) && slices.Index(there, false) < lastIndex(there, true) {
			shapes["append-not-prefix"] = true
		}
		if 0 < pages && pages < 6 {
			shapes["(some appends)"] = true
		}
		var w []bool
		for i := range 3 {
			w = append(w, bytes.Equal(tw[(2+i)*page:(3+i)*page], fill('W', 1)))
		}
		if slices.Contains(w, true) && slices.Contains(w, false) {
			shapes["write-torn"] = true
		}
	}
	c1, r1, c2 := exists(d+"/c1"), exists(d+"/r1"), exists(d+"/c2")
	if r1 || c2 {
		shapes["(names)"] = true
	}
	if c2 && !c1 && !r1 {
		shapes["dir-reorder"] = true
	}
	if c1 && r1 {
		shapes["dir-rename-split"] = true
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
	list := make([]string, 0, len(shapes))
	for s := range shapes {
		list = append(list, s)
	}
	slices.Sort(list)
	found := strings.Join(list, " ")
	if found == "" {
		found = "none"
	}
	return fmt.Sprintf("%s\tow=%s ap=%s tw=%s names=%s", found, letters(ow), letters(ap), letters(tw), strings.Join(names, ",")), nil
}

// laterBeforeEarlier: some j > i has xs[j] and not xs[i].
func laterBeforeEarlier(xs []bool) bool {
	for i := range xs {
		for j := i + 1; j < len(xs); j++ {
			if xs[j] && !xs[i] {
				return true
			}
		}
	}
	return false
}

func lastIndex(xs []bool, v bool) int {
	for i := len(xs) - 1; i >= 0; i-- {
		if xs[i] == v {
			return i
		}
	}
	return -1
}

// letters is a file, one letter per page.
func letters(data []byte) string {
	if data == nil {
		return "-"
	}
	var b strings.Builder
	for off := 0; off < len(data); off += page {
		pg := data[off:min(off+page, len(data))]
		switch {
		case len(pg) < page:
			b.WriteString("~")
		case bytes.Equal(pg, bytes.Repeat(pg[:1], page)):
			if pg[0] == 0 {
				b.WriteString("0")
			} else {
				b.WriteRune(rune(pg[0]))
			}
		default:
			b.WriteString("?")
		}
	}
	return b.String()
}

var (
	tableShapes = []string{"(some overwrites)", "(some appends)", "(names)", "overwrite-reorder", "append-hole", "append-not-data", "append-not-prefix", "write-torn", "dir-reorder", "dir-rename-split", "synced-lost", "mount-failed"}
	reShape     = regexp.MustCompile(`\([^)]*\)|\S+`)
)

// table is points.tsv (name, mode, entry, shapes, tree) as a Markdown
// table: crash points per configuration, and how many showed each shape.
func table(points string, out io.Writer) error {
	f, err := os.Open(points)
	if err != nil {
		return err
	}
	defer f.Close()
	var cols []string
	count, seen := map[string]int{}, map[[2]string]int{}
	r := bufio.NewReader(f)
	for {
		line, err := r.ReadString('\n')
		if line != "" {
			row := strings.Split(strings.TrimSuffix(line, "\n"), "\t")
			if len(row) != 5 {
				return fmt.Errorf("%s: a row of %d fields: %q", points, len(row), line)
			}
			col := row[0] + " (" + row[1] + ")"
			if !slices.Contains(cols, col) {
				cols = append(cols, col)
			}
			count[col]++
			for _, s := range reShape.FindAllString(row[3], -1) {
				seen[[2]string{s, col}]++
			}
		}
		if err == io.EOF {
			break
		} else if err != nil {
			return err
		}
	}
	fmt.Fprintln(out, "| shape | "+strings.Join(cols, " | ")+" |")
	fmt.Fprintln(out, "|---|"+strings.Repeat("---|", len(cols)))
	var cells []string
	for _, c := range cols {
		cells = append(cells, strconv.Itoa(count[c]))
	}
	fmt.Fprintln(out, "| crash points checked | "+strings.Join(cells, " | ")+" |")
	for _, s := range tableShapes {
		cells = cells[:0]
		for _, c := range cols {
			if n := seen[[2]string{s, c}]; n > 0 {
				cells = append(cells, strconv.Itoa(n))
			} else {
				cells = append(cells, "-")
			}
		}
		fmt.Fprintln(out, "| "+s+" | "+strings.Join(cells, " | ")+" |")
	}
	return nil
}
