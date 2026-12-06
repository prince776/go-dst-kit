// Command crash is the real-crash oracle's program: run.sh drives it as
// root on a Linux runner, a single static binary built in the job.
//
//	crash pages prep|run DIR natural|range|commit [SETTLE_SECONDS]
//	crash pages check DIR
//	crash torn prep|run DIR natural|range|commit [SETTLE_SECONDS]
//	crash torn check DIR
//	crash dirs prep|run DIR natural|commit [SETTLE_SECONDS]
//	crash dirs check DIR
//	crash nest prep|run DIR
//	crash nest check DIR          (NEST_DONE: the scenarios whose fsync
//	                             had returned at this crash point)
//	crash table POINTS.tsv
//
// Each workload makes unsynced changes on a file system mounted over
// dm-log-writes, whose order on disk is in question. prep makes the
// durable starting state (everything fsynced); run makes the changes in
// program order; check classifies one recovered tree: which crash shapes
// it shows, a tab, then the tree itself.
//
//	pages  overwrites and appends of single pages, a three-page write, a
//	       create, rename and create (natural, range, commit)
//	torn   single writes of many pages: in place, into a fragmented
//	       file, appended (natural, range, commit)
//	dirs   directory changes across three directories, some made durable
//	       by a file's or a directory's fsync (natural, commit)
//	nest   an fsync of a file or a directory inside directories made
//	       just before and never fsynced (natural). A scenario counts as
//	       lost only at crash points after its fsync returned (a mark in
//	       the log).
//
// natural leaves writeback to the kernel's flusher. commit fsyncs another
// file straight after the writes, which makes a journalling file system
// commit while the workload's data is still in the page cache (run.sh
// slows the flusher for it). range asks for writeback of the later pages
// first (sync_file_range, which starts writeback of a range and makes
// nothing durable): a legal request that gives the file system the
// chance to put a later page on disk before an earlier one.
//
// table turns run.sh's points.tsv into the result's Markdown tables, one
// per workload.
package main

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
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
	if os.Args[1] == "table" {
		if len(os.Args) != 3 {
			usage()
		}
		if err := table(os.Args[2], os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, "crash:", err)
			os.Exit(1)
		}
		return
	}
	wl, ok := workloads[os.Args[1]]
	if !ok || len(os.Args) < 4 {
		usage()
	}
	var err error
	switch os.Args[2] {
	case "prep":
		if len(os.Args) != 4 {
			usage()
		}
		err = wl.prep(os.Args[3])
	case "run":
		mode := ""
		if len(os.Args) > 4 {
			mode = os.Args[4]
		}
		settle := 35 * time.Second
		if len(os.Args) > 5 {
			s, perr := strconv.ParseFloat(os.Args[5], 64)
			if perr != nil {
				usage()
			}
			settle = time.Duration(s * float64(time.Second))
		}
		if len(os.Args) > 6 {
			usage()
		}
		err = wl.run(os.Args[3], mode, settle)
	case "check":
		if len(os.Args) != 4 {
			usage()
		}
		var line string
		line, err = wl.check(os.Args[3])
		if err == nil {
			fmt.Println(line)
		}
	default:
		usage()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "crash:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: crash pages|torn prep|run DIR natural|range|commit [SETTLE_SECONDS]\n       crash dirs prep|run DIR natural|commit [SETTLE_SECONDS]\n       crash nest prep|run DIR\n       crash pages|torn|dirs|nest check DIR\n       crash table POINTS.tsv")
	os.Exit(2)
}

// aWorkload is one crash workload: how to make its durable state, make
// its unsynced changes, and classify a recovered tree.
type aWorkload struct {
	prep  func(d string) error
	run   func(d, mode string, settle time.Duration) error
	check func(d string) (string, error)
}

var workloads = map[string]aWorkload{
	"pages": {pagesPrep, pagesRun, pagesCheck},
	"torn":  {tornPrep, tornRun, tornCheck},
	"dirs":  {dirsPrep, dirsRun, dirsCheck},
	"nest":  {nestPrep, nestRun, nestCheck},
}

func fill(b byte, pages int) []byte { return bytes.Repeat([]byte{b}, pages*page) }

// fsyncPath fsyncs a file or a directory by name.
func fsyncPath(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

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

// readFile is the file's contents, or nil if it isn't there or can't be
// read (a damaged file on a file system without a journal reads as EIO:
// that counts as lost, it must not crash the checker).
func readFile(name string) []byte {
	b, err := os.ReadFile(name)
	if err != nil {
		return nil
	}
	if b == nil {
		b = []byte{}
	}
	return b
}

func exists(name string) bool {
	_, err := os.Stat(name)
	return err == nil
}

func isDir(name string) bool {
	st, err := os.Stat(name)
	return err == nil && st.IsDir()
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

// runs run-length encodes page letters: "t*600W*424".
func runs(pageLetters string) string {
	var b strings.Builder
	for i := 0; i < len(pageLetters); {
		j := i
		for j < len(pageLetters) && pageLetters[j] == pageLetters[i] {
			j++
		}
		b.WriteByte(pageLetters[i])
		if j-i > 1 {
			fmt.Fprintf(&b, "*%d", j-i)
		}
		i = j
	}
	if b.Len() == 0 {
		return "(empty)"
	}
	return b.String()
}

// shapeSet collects a check's shapes and prints them sorted, "none" for
// none.
type shapeSet map[string]bool

func (s shapeSet) add(shapes ...string) {
	for _, shape := range shapes {
		s[shape] = true
	}
}

func (s shapeSet) String() string {
	list := make([]string, 0, len(s))
	for shape := range s {
		list = append(list, shape)
	}
	slices.Sort(list)
	if len(list) == 0 {
		return "none"
	}
	return strings.Join(list, " ")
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

var (
	// shapeOrder is each workload's shapes in table-row order (the
	// bracketed rows first for pages: how far the crash points got, not
	// shapes of interest); mount-failed comes last in every table.
	shapeOrder = map[string][]string{
		"pages": {"(some overwrites)", "(some appends)", "(names)", "overwrite-reorder", "append-hole", "append-not-data", "append-not-prefix", "write-torn", "dir-reorder", "dir-rename-split", "synced-lost"},
		"torn":  {"torn-overwrite", "torn-overwrite-not-prefix", "torn-append", "torn-append-not-data", "torn-in-page", "torn-append-mid-page", "synced-lost"},
		"dirs":  {"dir-reorder", "dir-reorder-fsync", "dir-rename-split", "dir-data-lost", "synced-lost"},
		"nest":  {"(synced:a)", "(synced:b)", "(synced:c)", "(synced:d)", "(synced:e)", "(synced:f)", "(synced:g)", "lost:a", "lost:b", "lost:c", "lost:d", "lost:e", "lost:f", "lost:g"},
	}
	workloadOrder = []string{"pages", "torn", "dirs", "nest"}
	reShape       = regexp.MustCompile(`\([^)]*\)|\S+`)
)

// table is points.tsv (name, workload, mode, entry, shapes, tree) as one
// Markdown table per workload: crash points per configuration, and how
// many showed each shape.
func table(points string, out io.Writer) error {
	f, err := os.Open(points)
	if err != nil {
		return err
	}
	defer f.Close()
	var rows [][]string
	r := bufio.NewReader(f)
	for {
		line, err := r.ReadString('\n')
		if line != "" {
			row := strings.Split(strings.TrimSuffix(line, "\n"), "\t")
			if len(row) != 6 {
				return fmt.Errorf("%s: a row of %d fields: %q", points, len(row), line)
			}
			rows = append(rows, row)
		}
		if err == io.EOF {
			break
		} else if err != nil {
			return err
		}
	}
	for _, wl := range workloadOrder {
		var cols []string
		count, seen := map[string]int{}, map[[2]string]int{}
		for _, row := range rows {
			if row[1] != wl {
				continue
			}
			col := row[0] + " (" + row[2] + ")"
			if !slices.Contains(cols, col) {
				cols = append(cols, col)
			}
			count[col]++
			for _, s := range reShape.FindAllString(row[4], -1) {
				seen[[2]string{s, col}]++
			}
		}
		if len(cols) == 0 {
			continue
		}
		fmt.Fprintf(out, "Workload %s:\n\n", wl)
		fmt.Fprintln(out, "| shape | "+strings.Join(cols, " | ")+" |")
		fmt.Fprintln(out, "|---|"+strings.Repeat("---|", len(cols)))
		cells := make([]string, 0, len(cols))
		for _, c := range cols {
			cells = append(cells, strconv.Itoa(count[c]))
		}
		fmt.Fprintln(out, "| crash points checked | "+strings.Join(cells, " | ")+" |")
		for _, s := range append(slices.Clone(shapeOrder[wl]), "mount-failed") {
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
		fmt.Fprintln(out)
	}
	return nil
}
