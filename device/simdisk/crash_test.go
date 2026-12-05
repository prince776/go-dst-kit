package simdisk_test

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"math/rand/v2"
	"os"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/prince776/go-dst-kit/device/simdisk"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/sched"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

// ---- operation sequences over files a, b, d/c (d always exists) ----

type kind int

const (
	kCreate kind = iota
	kWrite
	kTrunc
	kSync
	kSyncDir
	kRename
	kRemove
	kLink
)

type fop struct {
	k        kind
	name, to string
	data     string
	size     int
	over     bool // a write at offset 0 (an overwrite, or the first bytes), not an append
}

func (o fop) String() string {
	switch o.k {
	case kCreate:
		return "create " + o.name
	case kWrite:
		if o.over {
			return fmt.Sprintf("writeat0 %s %q", o.name, o.data)
		}
		return fmt.Sprintf("write %s %q", o.name, o.data)
	case kTrunc:
		return fmt.Sprintf("truncate %s %d", o.name, o.size)
	case kSync:
		return "sync " + o.name
	case kSyncDir:
		return "syncdir " + o.name
	case kRename:
		return "rename " + o.name + " " + o.to
	case kLink:
		return "link " + o.name + " " + o.to
	default:
		return "remove " + o.name
	}
}

var files = []string{"a", "b", "d/c"}

func gen(r *rand.Rand, n int) []fop { return genAfter(r, n, false) }

// genAfter is gen, after (if synced) a head that leaves the file a
// durable with "stuv" (two pages) and an unsynced overwrite of both
// pages in part ("pqr"): what out-of-order write-back shows in, and few
// short random sequences reach. n counts the operations after the head.
func genAfter(r *rand.Rand, n int, synced bool) []fop {
	live := map[string]bool{}
	ino := map[string]int{} // which file each live name is (links share one)
	inos := 0
	var ops []fop
	if synced {
		ops = []fop{{k: kCreate, name: "a"}, {k: kWrite, name: "a", data: "stuv"}, {k: kSync, name: "a"}, {k: kSyncDir, name: "."},
			{k: kWrite, name: "a", data: "pqr", over: true}}
		live["a"], ino["a"], inos = true, 1, 1
		n += len(ops)
	}
	for len(ops) < n {
		name := files[r.IntN(len(files))]
		var o fop
		switch k := r.IntN(9); {
		case !live[name] || k == 0:
			if live[name] {
				continue
			}
			o = fop{k: kCreate, name: name}
		case k <= 2:
			o = fop{k: kWrite, name: name, data: []string{"x", "yz", "pqr"}[r.IntN(3)], over: r.IntN(4) == 0}
		case k == 3:
			o = fop{k: kTrunc, name: name, size: r.IntN(3)}
		case k == 4:
			o = fop{k: kSync, name: name}
		case k == 5:
			o = fop{k: kSyncDir, name: []string{".", "d"}[r.IntN(2)]}
		case k == 6:
			to := files[r.IntN(len(files))]
			if to == name {
				continue
			}
			if live[to] && ino[to] == ino[name] {
				continue // two names of one file: POSIX's rename does nothing
			}
			o = fop{k: kRename, name: name, to: to}
			delete(live, name)
			live[to] = true
			ino[to] = ino[name]
		case k == 8:
			to := files[r.IntN(len(files))]
			if live[to] {
				continue
			}
			o = fop{k: kLink, name: name, to: to}
			live[to] = true
			ino[to] = ino[name]
		default:
			o = fop{k: kRemove, name: name}
			delete(live, name)
		}
		if o.k == kCreate {
			inos++
			ino[name] = inos
			live[name] = true
		}
		ops = append(ops, o)
	}
	return ops
}

// ---- the reference model, written from the rules in the package doc ----

type dop struct {
	write bool
	off   int
	data  string
	size  int
}

func (d dop) apply(s string) string {
	if !d.write {
		if d.size <= len(s) {
			return s[:d.size]
		}
		return s + strings.Repeat("\x00", d.size-len(s))
	}
	for len(s) < d.off+len(d.data) {
		s += "\x00"
	}
	return s[:d.off] + d.data + s[d.off+len(d.data):]
}

type obj struct {
	durable string
	pending []dop // harsh mode only
}

type mop struct {
	k        kind // kCreate, kRemove, kRename
	name, to string
	o        *obj
}

// entry is one unsynced operation in issue order (ordered mode).
type entry struct {
	data bool
	d    dop
	o    *obj
	m    mop
}

type model struct {
	ordered  bool
	holes    bool // files may be written back out of order (disk.holes)
	anyOrder bool // and as data=writeback does (disk.data-writeback)
	dirs     bool // harsh mode: directory changes survive per name (UnorderedDirs)
	// strict: a Sync covers only what it names (disk.fsync-strict); else
	// a file's Sync also keeps its names ([fsync-keeps-path]).
	strict bool
	// tornBytes: a torn write is cut at any byte (disk.torn-bytes); else
	// at a page boundary of what it overwrites ([torn-at-pages]). page is
	// the disk's page size.
	tornBytes bool
	page      int
	live      map[string]*obj
	liveData  map[*obj]string
	durNS     map[string]*obj
	meta      []mop   // harsh mode
	all       []entry // ordered mode
}

func newModel(ordered bool) *model {
	return &model{ordered: ordered, page: 4096, live: map[string]*obj{}, liveData: map[*obj]string{}, durNS: map[string]*obj{}}
}

func applyMeta(ns map[string]*obj, m mop) {
	switch m.k {
	case kCreate:
		ns[m.name] = m.o
	case kRemove:
		delete(ns, m.name)
	case kRename:
		if ns[m.name] == m.o {
			delete(ns, m.name)
		}
		ns[m.to] = m.o
	}
}

func (m *model) data(o *obj, d dop) {
	m.liveData[o] = d.apply(m.liveData[o])
	if m.ordered {
		m.all = append(m.all, entry{data: true, d: d, o: o})
	} else {
		o.pending = append(o.pending, d)
	}
}

func (m *model) metaOp(x mop) {
	if m.ordered {
		m.all = append(m.all, entry{m: x})
	} else {
		m.meta = append(m.meta, x)
	}
}

func (m *model) commitAll() {
	for _, e := range m.all {
		if e.data {
			e.o.durable = e.d.apply(e.o.durable)
		} else {
			applyMeta(m.durNS, e.m)
		}
	}
	m.all = nil
}

func dirOf(name string) string { return path.Dir(name) }

// names lists the names a directory change touches.
func (x mop) names() []string {
	if x.k == kRename {
		return []string{x.name, x.to}
	}
	return []string{x.name}
}

func (x mop) inDir(dir string) bool {
	return dirOf(x.name) == dir || (x.k == kRename && dirOf(x.to) == dir)
}

// unorderedSurvivors lists every set of meta's changes an UnorderedDirs
// crash may keep, each in issue order: a change survives only if every
// earlier change to each of its names does.
func unorderedSurvivors(meta []mop) [][]mop {
	var out [][]mop
	var rec func(i int, kept []mop, dropped map[string]bool)
	rec = func(i int, kept []mop, dropped map[string]bool) {
		if i == len(meta) {
			out = append(out, kept)
			return
		}
		x := meta[i]
		if !slices.ContainsFunc(x.names(), func(n string) bool { return dropped[n] }) {
			rec(i+1, append(slices.Clone(kept), x), dropped)
		}
		d := maps.Clone(dropped)
		for _, n := range x.names() {
			d[n] = true
		}
		rec(i+1, kept, d)
	}
	rec(0, nil, map[string]bool{})
	return out
}

func (m *model) do(o fop) {
	switch o.k {
	case kCreate:
		x := &obj{}
		m.live[o.name] = x
		m.liveData[x] = ""
		m.metaOp(mop{k: kCreate, name: o.name, o: x})
	case kWrite:
		x := m.live[o.name]
		off := len(m.liveData[x])
		if o.over {
			off = 0
		}
		m.data(x, dop{write: true, off: off, data: o.data})
	case kTrunc:
		x := m.live[o.name]
		m.data(x, dop{size: o.size})
	case kSync:
		if m.ordered {
			m.commitAll()
			return
		}
		x := m.live[o.name]
		for _, d := range x.pending {
			x.durable = d.apply(x.durable)
		}
		x.pending = nil
		if m.strict {
			return
		}
		// The file's names go with it: the changes that gave it one, and
		// every earlier change to a name one of those touches (a name's
		// changes stay in order). The directories here are durable from
		// the start; fresh ones are TestFsyncKeepsPath's.
		covered := map[int]bool{}
		names := map[string]bool{}
		for changed := true; changed; {
			changed = false
			for i := len(m.meta) - 1; i >= 0; i-- {
				c := m.meta[i]
				if covered[i] {
					continue
				}
				if !((c.k == kCreate || c.k == kRename) && c.o == x) && !slices.ContainsFunc(c.names(), func(n string) bool { return names[n] }) {
					continue
				}
				covered[i], changed = true, true
				for _, n := range c.names() {
					names[n] = true
				}
			}
		}
		var rest []mop
		for i, c := range m.meta {
			if covered[i] {
				applyMeta(m.durNS, c)
			} else {
				rest = append(rest, c)
			}
		}
		m.meta = rest
	case kSyncDir:
		if m.ordered {
			m.commitAll()
			return
		}
		last := -1
		for i, x := range m.meta {
			if x.inDir(o.name) {
				last = i
			}
		}
		if !m.dirs {
			for _, x := range m.meta[:last+1] {
				applyMeta(m.durNS, x)
			}
			m.meta = m.meta[last+1:]
			return
		}
		// Unordered: this directory's changes, and every earlier change to
		// a name one of those (or of these) touches.
		covered := map[int]bool{}
		names := map[string]bool{}
		for i := last; i >= 0; i-- {
			x := m.meta[i]
			if x.inDir(o.name) || slices.ContainsFunc(x.names(), func(n string) bool { return names[n] }) {
				covered[i] = true
				for _, n := range x.names() {
					names[n] = true
				}
			}
		}
		var rest []mop
		for i, x := range m.meta {
			if covered[i] {
				applyMeta(m.durNS, x)
			} else {
				rest = append(rest, x)
			}
		}
		m.meta = rest
	case kRename:
		x := m.live[o.name]
		delete(m.live, o.name)
		m.live[o.to] = x
		m.metaOp(mop{k: kRename, name: o.name, to: o.to, o: x})
	case kRemove:
		delete(m.live, o.name)
		m.metaOp(mop{k: kRemove, name: o.name})
	case kLink:
		x := m.live[o.name]
		m.live[o.to] = x
		m.metaOp(mop{k: kCreate, name: o.to, o: x}) // a second name: a create of the same file
	}
}

func render(ns map[string]*obj, content func(*obj) string) string {
	var parts []string
	for _, n := range slices.Sorted(maps.Keys(ns)) {
		parts = append(parts, n+"="+content(ns[n]))
	}
	return strings.Join(parts, ";")
}

// tornVariants lists what a write d to a file holding s may leave if it
// is torn. With disk.torn-bytes: a strict, non-empty prefix of its data.
// Else, as a file system tears: of the bytes of s it overwrites, a
// prefix that ends at a page boundary, or all of them if it also
// appends; nothing of what it appends.
func (m *model) tornVariants(s string, d dop) []string {
	var out []string
	if !d.write || len(d.data) < 2 {
		return nil
	}
	for n := 1; n < len(d.data); n++ {
		end := d.off + n // the cut, as an offset in the file
		wholeOverwrite := end == len(s) && d.off+len(d.data) > len(s)
		if !m.tornBytes && !(end < len(s) && end%m.page == 0) && !wholeOverwrite {
			continue
		}
		out = append(out, dop{write: true, off: d.off, data: d.data[:n]}.apply(s))
	}
	return out
}

// testPage is the page size the hole tests give the disk: small, so the
// model's few-byte files span several pages.
const testPage = 2

// holeVariants lists what a file may hold after an out-of-order
// write-back (disk.holes): each page of its durable content old or as
// last written, and what the writes added past the durable size there up
// to a cut (the durable size, a page boundary past it, the written
// size). With anyOrder (disk.data-writeback) also: its size durable or
// last written, each page from its last written content or its durable
// content (zeros past either's end). A file with an unsynced truncate
// has none (the prefix rule only).
func (m *model) holeVariants(o *obj) []string { return m.holeVariantsOf(o.durable, o.pending) }

// holeVariantsOf is holeVariants for a file whose durable content is
// durable and whose unsynced operations are pending.
func (m *model) holeVariantsOf(durable string, pending []dop) []string {
	if len(pending) == 0 || slices.ContainsFunc(pending, func(d dop) bool { return !d.write }) {
		return nil
	}
	live := durable
	for _, d := range pending {
		live = d.apply(live)
	}
	var out []string
	if m.holes {
		cuts := []int{len(durable)}
		for b := (len(durable)/testPage + 1) * testPage; b < len(live); b += testPage {
			cuts = append(cuts, b)
		}
		if len(live) > len(durable) {
			cuts = append(cuts, len(live))
		}
		for _, cut := range cuts {
			var rec func(off int, acc string)
			rec = func(off int, acc string) {
				if off >= len(durable) {
					out = append(out, acc+live[len(durable):cut])
					return
				}
				end := min(off+testPage, len(durable))
				rec(end, acc+durable[off:end])
				rec(end, acc+live[off:end])
			}
			rec(0, "")
		}
	}
	if !m.anyOrder {
		return out
	}
	pageOf := func(src string, off, size int) string {
		b := make([]byte, min(off+testPage, size)-off)
		if off < len(src) {
			copy(b, src[off:min(off+testPage, len(src))])
		}
		return string(b)
	}
	for _, size := range []int{len(durable), len(live)} {
		var rec func(off int, acc string)
		rec = func(off int, acc string) {
			if off >= size {
				out = append(out, acc)
				return
			}
			rec(off+testPage, acc+pageOf(durable, off, size))
			rec(off+testPage, acc+pageOf(live, off, size))
		}
		rec(0, "")
	}
	return out
}

// legal lists every state a crash may leave.
func (m *model) legal() map[string]bool {
	out := map[string]bool{}
	if m.ordered {
		// A file's unsynced data operations, for holes: every one in the
		// queue, whatever the cut.
		pending := map[*obj][]dop{}
		for _, e := range m.all {
			if e.data {
				pending[e.o] = append(pending[e.o], e.d)
			}
		}
		for k := 0; k <= len(m.all); k++ {
			ns := maps.Clone(m.durNS)
			cont := map[*obj]string{}
			get := func(o *obj) string {
				if c, ok := cont[o]; ok {
					return c
				}
				return o.durable
			}
			for _, e := range m.all[:k] {
				if e.data {
					cont[e.o] = e.d.apply(get(e.o))
				} else {
					applyMeta(ns, e.m)
				}
			}
			// Each file: its content at the cut (the entry at the cut maybe
			// torn) or, with holes, any of its hole variants.
			choices := func(o *obj) []string {
				opts := []string{get(o)}
				if k < len(m.all) && m.all[k].data && m.all[k].o == o {
					opts = append(opts, m.tornVariants(get(o), m.all[k].d)...)
				}
				opts = append(opts, m.holeVariantsOf(o.durable, pending[o])...)
				return opts
			}
			names := slices.Sorted(maps.Keys(ns))
			var rec func(i int, acc map[*obj]string)
			rec = func(i int, acc map[*obj]string) {
				if i == len(names) {
					out[render(ns, func(o *obj) string { return acc[o] })] = true
					return
				}
				o := ns[names[i]]
				if _, done := acc[o]; done {
					rec(i+1, acc)
					return
				}
				for _, v := range choices(o) {
					next := maps.Clone(acc)
					next[o] = v
					rec(i+1, next)
				}
			}
			rec(0, map[*obj]string{})
		}
		return out
	}
	survivors := unorderedSurvivors(m.meta)
	if !m.dirs {
		survivors = nil
		for k := 0; k <= len(m.meta); k++ {
			survivors = append(survivors, m.meta[:k])
		}
	}
	for _, kept := range survivors {
		ns := maps.Clone(m.durNS)
		for _, x := range kept {
			applyMeta(ns, x)
		}
		names := slices.Sorted(maps.Keys(ns))
		var rec func(i int, acc map[*obj]string)
		rec = func(i int, acc map[*obj]string) {
			if i == len(names) {
				out[render(ns, func(o *obj) string { return acc[o] })] = true
				return
			}
			o := ns[names[i]]
			if _, done := acc[o]; done {
				rec(i+1, acc)
				return
			}
			s := o.durable
			for j := 0; j <= len(o.pending); j++ {
				opts := []string{s}
				if j < len(o.pending) {
					opts = append(opts, m.tornVariants(s, o.pending[j])...)
				}
				for _, v := range opts {
					next := maps.Clone(acc)
					next[o] = v
					rec(i+1, next)
				}
				if j < len(o.pending) {
					s = o.pending[j].apply(s)
				}
			}
			for _, v := range m.holeVariants(o) {
				next := maps.Clone(acc)
				next[o] = v
				rec(i+1, next)
			}
		}
		rec(0, map[*obj]string{})
	}
	return out
}

// ---- the same sequence on the simulated disk ----

// writeOp is the write o: through f (opened O_APPEND) at the file's end,
// or, for an overwrite, at offset 0 through a handle of its own (an
// O_APPEND handle's WriteAt is refused).
func writeOp(fsys dst.FS, f dst.File, o fop) error {
	if !o.over {
		_, err := f.Write([]byte(o.data))
		return err
	}
	g, err := fsys.OpenFile(o.name, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	defer g.Close()
	_, err = g.WriteAt([]byte(o.data), 0)
	return err
}

func play(t *testing.T, ops []fop, seed uint64, ordered bool) (got string, legal map[string]bool) {
	t.Helper()
	return playHoles(t, ops, seed, ordered, 0)
}

// playHoles is play on a disk whose files are written back page by page
// with probability holeProb per crash and file (testPage-byte pages).
func playHoles(t *testing.T, ops []fop, seed uint64, ordered bool, holeProb float64) (got string, legal map[string]bool) {
	t.Helper()
	return playDisk(t, ops, seed, testOpts{Ordered: ordered, HoleProb: holeProb})
}

// playDirs is play on a harsh disk with UnorderedDirs.
func playDirs(t *testing.T, ops []fop, seed uint64) (got string, legal map[string]bool) {
	t.Helper()
	return playDisk(t, ops, seed, testOpts{UnorderedDirs: true})
}

// playDisk is play on a disk with opts' Ordered, HoleProb and
// UnorderedDirs (torn writes at 0.5, testPage-byte pages).
func playDisk(t *testing.T, ops []fop, seed uint64, opts testOpts) (got string, legal map[string]bool) {
	t.Helper()
	return playDiskMounts(t, ops, seed, opts, nil)
}

// playDiskMounts is playDisk on a machine with further disks mounted.
func playDiskMounts(t *testing.T, ops []fop, seed uint64, opts testOpts, mounts map[string]testOpts) (got string, legal map[string]bool) {
	t.Helper()
	ordered := opts.Ordered
	m := newModel(ordered)
	m.holes, m.anyOrder = opts.HoleProb > 0, opts.WritebackProb > 0
	m.dirs = opts.UnorderedDirs && !ordered
	m.strict, m.tornBytes, m.page = opts.StrictFsync, opts.TornBytesProb > 0, testPage
	opts.TornWriteProb, opts.PageSize = 0.5, testPage
	var failure error
	all := []testOpts{opts}
	mo := map[string]simdisk.Options{}
	for dir, o := range mounts {
		o.PageSize = testPage
		all, mo[dir] = append(all, o), o.disk()
	}
	if len(mo) == 0 {
		mo = nil
	}
	sim := newSim(seed, all...)
	disk := sim.AddMachine("disk", simworld.MachineOptions{Disk: opts.disk(), Mounts: mo})
	res := sim.Run(func(*dst.World) {
		fsys := disk.World.FS()
		check := func(err error) {
			if err != nil && failure == nil {
				failure = err
			}
		}
		check(fsys.Mkdir("d", 0o755))
		check(dst.SyncDir(fsys, "."))
		for _, o := range ops {
			switch o.k {
			case kCreate:
				f, err := fsys.OpenFile(o.name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
				check(err)
				if err == nil {
					f.Close()
				}
			case kWrite, kTrunc, kSync:
				f, err := fsys.OpenFile(o.name, os.O_WRONLY|os.O_APPEND, 0)
				check(err)
				switch o.k {
				case kWrite:
					err = writeOp(fsys, f, o)
				case kTrunc:
					err = f.Truncate(int64(o.size))
				default:
					err = f.Sync()
				}
				check(err)
				f.Close()
			case kSyncDir:
				check(dst.SyncDir(fsys, o.name))
			case kRename:
				check(fsys.Rename(o.name, o.to))
			case kRemove:
				check(fsys.Remove(o.name))
			case kLink:
				check(dst.Link(fsys, o.name, o.to))
			}
			m.do(o)
			// [read-your-writes]: the live view always matches the model.
			for _, n := range files {
				b, err := dst.ReadFile(fsys, n)
				x, want := m.live[n]
				if want != (err == nil) || (want && string(b) != m.liveData[x]) {
					check(fmt.Errorf("after %v, %s reads %q (err %v); want exists=%v %q", o, n, b, err, want, m.liveData[x]))
				}
			}
		}
		legal = m.legal()
		disk.Crash()
		ns := map[string]*obj{}
		cont := map[*obj]string{}
		for _, n := range files {
			b, err := dst.ReadFile(fsys, n)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			check(err)
			o := &obj{}
			ns[n], cont[o] = o, string(b)
		}
		got = render(ns, func(o *obj) string { return cont[o] })
	})
	if res.Err != nil {
		t.Fatalf("%v: %v", ops, res.Err)
	}
	if failure != nil {
		t.Fatalf("%v: %v", ops, failure)
	}
	return got, legal
}

// Verifies: [crash-is-legal], [crash-explores] (with holes), [holes-ordered], [holes-append-prefix]
// Fails if: in either mode with holes, a crash leaves a state that neither
// the prefix rules nor out-of-order page write-back allow (a page with
// content that was never written there; an appended page missing before
// one that is there, or a size past the data that reached the disk), or
// some legal state, holes included, never happens; or, against vacuity,
// no explored sequence has a state only holes allow.
func TestCrashHoles(t *testing.T) {
	for _, ordered := range []bool{false, true} {
		testCrashHoles(t, testOpts{Ordered: ordered, HoleProb: 0.5}, "holes")
	}
}

// Verifies: [data-writeback], [crash-is-legal], [crash-explores] (with
// disk.data-writeback)
// Fails if: in either mode with disk.data-writeback, a crash leaves a
// state that neither the prefix rules nor a data=writeback file system
// allow (a size neither durable nor last written, a page neither its
// durable content, its written content nor, past the durable end,
// zeros), or one of those states never happens (among them a page of
// zeros inside the size before a page that holds its data); or, against
// vacuity, no explored sequence has a state only it allows.
func TestCrashDataWriteback(t *testing.T) {
	for _, ordered := range []bool{false, true} {
		testCrashHoles(t, testOpts{Ordered: ordered, WritebackProb: 0.5}, "data-writeback")
	}
}

// testCrashHoles is TestCrashHoles for a disk of opts (what, for the
// messages).
func testCrashHoles(t *testing.T, opts testOpts, what string) {
	mode := modeName(opts.Ordered)
	r := rand.New(rand.NewPCG(42, 2))
	for i := range shortOr(250, 1000) {
		ops := gen(r, 1+r.IntN(10))
		for s := range uint64(3) {
			got, legal := playDisk(t, ops, uint64(i)*8+s, opts)
			if !legal[got] {
				t.Fatalf("%s, "+what+": after %v and a crash, %q isn't legal; legal:\n  %s", mode, ops, got, strings.Join(slices.Sorted(maps.Keys(legal)), "\n  "))
			}
		}
	}
	r = rand.New(rand.NewPCG(7, 2))
	checked, holeOnly := 0, 0
	for i := range 300 {
		// Half of them after an unsynced overwrite of a synced file.
		var ops []fop
		if i%2 == 1 {
			ops = genAfter(r, r.IntN(4), true)
		} else {
			ops = gen(r, 1+r.IntN(5))
		}
		_, legal := playDisk(t, ops, 0, opts)
		if len(legal) > 16 {
			continue
		}
		checked++
		_, prefixOnly := play(t, ops, 0, opts.Ordered)
		if len(legal) > len(prefixOnly) {
			holeOnly++
		}
		seen := map[string]bool{}
		for s := uint64(1); s <= 3000 && len(seen) < len(legal); s++ {
			got, _ := playDisk(t, ops, s, opts)
			seen[got] = true
		}
		for o := range legal {
			if !seen[o] {
				t.Fatalf("%s, "+what+": after %v, legal state %q never happened in 3000 seeds (saw %v)", mode, ops, o, slices.Sorted(maps.Keys(seen)))
			}
		}
	}
	if checked < 100 || holeOnly < 10 {
		t.Fatalf("%s, "+what+": %d sequences explored, %d with states only holes allow; want at least 100 and 10", mode, checked, holeOnly)
	}
}

// bystanders plays two rounds of unsynced work and a crash on a disk of
// opts (with torn writes at 0.5), and returns after each crash: the file
// h (three unsynced pages appended each round: the one file holes can
// change); the files a and b (each round truncates them before writing,
// and a file with a truncate pending is never written back page by
// page); and which of the round's new names exist (two creates and a
// rename, never synced: what unordered directory changes decide). h's
// writes come first, so in harsh mode its hole draws come before the
// others' prefixes and tears; in ordered mode, before the next crash's.
func bystanders(t *testing.T, seed uint64, opts testOpts) (h, files, names [2]string) {
	t.Helper()
	// (Tears at any byte, so the other files take many forms: a tear's
	// length is drawn from the stream holes must not move.)
	opts.TornWriteProb, opts.TornBytesProb, opts.PageSize = 0.5, 0.5, testPage
	sim := newSim(seed, opts)
	disk := sim.AddMachine("disk", simworld.MachineOptions{Disk: opts.disk()})
	res := sim.Run(func(*dst.World) {
		fsys := disk.World.FS()
		must := func(err error) {
			if err != nil {
				panic(err)
			}
		}
		file := func(name string, flag int, do func(f dst.File) error) {
			f, err := fsys.OpenFile(name, flag, 0o644)
			must(err)
			must(do(f))
			must(f.Close())
		}
		write := func(name, data string) {
			file(name, os.O_WRONLY|os.O_APPEND, func(f dst.File) error { _, err := f.Write([]byte(data)); return err })
		}
		for _, name := range []string{"h", "a", "b"} {
			file(name, os.O_CREATE|os.O_WRONLY, func(f dst.File) error {
				if _, err := f.Write([]byte(strings.Repeat(strings.ToUpper(name), 4))); err != nil {
					return err
				}
				return f.Sync()
			})
		}
		must(dst.SyncDir(fsys, "."))
		for round := range 2 {
			write("h", "xyzwuv")
			file("a", os.O_WRONLY, func(f dst.File) error { return f.Truncate(1) })
			write("a", "pqrs")
			write("a", "tu")
			file("b", os.O_WRONLY, func(f dst.File) error { return f.Truncate(2) })
			write("b", "klmn")
			c, e, g := fmt.Sprint("c", round), fmt.Sprint("e", round), fmt.Sprint("g", round)
			for _, name := range []string{c, e} {
				file(name, os.O_CREATE|os.O_WRONLY, func(f dst.File) error { return nil })
			}
			must(fsys.Rename(c, g))
			disk.Crash()
			disk.PowerOn()
			for _, name := range []string{"h", "a", "b", c, e, g} {
				b, err := dst.ReadFile(fsys, name)
				switch {
				case errors.Is(err, fs.ErrNotExist):
					names[round] += name + " is gone;"
				case err != nil:
					panic(err)
				case name == "h":
					h[round] = string(b)
				case name == "a" || name == "b":
					files[round] += name + "=" + string(b) + ";"
				default:
					names[round] += name + " is there;"
				}
			}
		}
	})
	if res.Err != nil {
		t.Fatalf("seed %d: %v", seed, res.Err)
	}
	return h, files, names
}

// Verifies: [holes-own-stream]
// Fails if: a disk whose hole draws all say "no" (a tiny HoleProb) ends a
// crash differently from a disk without holes, for any sequence and seed:
// a hole decision taken from the disk's main stream shifts every later
// prefix and tear; or, against vacuity, holes at 0.5 never change an
// outcome.
// And for holes that do happen (bystanders, 0.5, two crashes): fails if
// anything holes can't touch (two files never written back page by page,
// and which new names survive) differs, after either crash, from the same
// seed's run without holes: a hole's page choices, or its decision, drawn
// from the main stream shift the other files' prefixes and tears (harsh
// mode) or the next crash's (ordered mode). Against vacuity: the holed
// file must differ in some seeds, in each mode and after each crash, and
// what is compared must vary with the seed (it is drawn, not fixed).
func TestHolesOwnStream(t *testing.T) {
	for _, ordered := range []bool{false, true} {
		var holed [2]int
		var kinds [2]map[string]bool
		kinds[0], kinds[1] = map[string]bool{}, map[string]bool{}
		for seed := uint64(1); seed <= 400; seed++ {
			hOff, filesOff, namesOff := bystanders(t, seed, testOpts{Ordered: ordered})
			hOn, filesOn, namesOn := bystanders(t, seed, testOpts{Ordered: ordered, HoleProb: 0.5})
			for round := range 2 {
				on, off := [2]string{filesOn[0] + namesOn[0], filesOn[1] + namesOn[1]}, [2]string{filesOff[0] + namesOff[0], filesOff[1] + namesOff[1]}
				if on[round] != off[round] {
					t.Fatalf("%s, seed %d, crash %d: with holes at 0.5 what holes can't touch is\n  %q\nwithout holes\n  %q", modeName(ordered), seed, round+1, on[round], off[round])
				}
				if hOn[round] != hOff[round] {
					holed[round]++
				}
				kinds[round][off[round]] = true
			}
		}
		for round := range 2 {
			if holed[round] < 20 || len(kinds[round]) < 10 {
				t.Fatalf("%s, crash %d: holes changed the holed file in %d of 400 seeds (want 20 or more), and the rest took %d forms (want 10 or more)", modeName(ordered), round+1, holed[round], len(kinds[round]))
			}
		}
	}

	for _, ordered := range []bool{false, true} {
		r := rand.New(rand.NewPCG(9, 3))
		changed := 0
		for i := range 1000 {
			ops := gen(r, 1+r.IntN(10))
			for s := range uint64(3) {
				seed := uint64(i)*8 + s
				off, _ := play(t, ops, seed, ordered)
				never, _ := playHoles(t, ops, seed, ordered, 1e-300)
				if never != off {
					t.Fatalf("%s: after %v, seed %d: %q with holes that never fire, %q without holes", modeName(ordered), ops, seed, never, off)
				}
				if on, _ := playHoles(t, ops, seed, ordered, 0.5); on != off {
					changed++
				}
			}
		}
		if changed == 0 {
			t.Fatalf("%s: holes at 0.5 never changed a crash's outcome", modeName(ordered))
		}
		t.Logf("%s: holes at 0.5 changed %d of 3000 outcomes", modeName(ordered), changed)
	}
}

// Verifies: [dirs-own-stream]
// Fails if: on a harsh disk, turning disk.dirs-unordered on changes any
// file's content after either of two crashes (bystanders: three files
// with unsynced writes, beside directory changes never synced), for any
// of 400 seeds: a directory change's decision drawn from the disk's main
// stream shifts the files' prefixes and tears. Against vacuity: the
// names that survive must differ with it in 20 or more seeds per crash
// (it does decide something), and the files' contents take 10 or more
// forms (they are drawn).
func TestDirsOwnStream(t *testing.T) {
	var differ [2]int
	var kinds [2]map[string]bool
	kinds[0], kinds[1] = map[string]bool{}, map[string]bool{}
	for seed := uint64(1); seed <= 400; seed++ {
		hOff, filesOff, namesOff := bystanders(t, seed, testOpts{})
		hOn, filesOn, namesOn := bystanders(t, seed, testOpts{UnorderedDirs: true})
		for round := range 2 {
			if on, off := hOn[round]+";"+filesOn[round], hOff[round]+";"+filesOff[round]; on != off {
				t.Fatalf("seed %d, crash %d: with unordered directory changes the files are\n  %q\nwithout\n  %q", seed, round+1, on, off)
			}
			if namesOn[round] != namesOff[round] {
				differ[round]++
			}
			kinds[round][hOff[round]+";"+filesOff[round]] = true
		}
	}
	for round := range 2 {
		if differ[round] < 20 || len(kinds[round]) < 10 {
			t.Fatalf("crash %d: unordered directory changes changed the surviving names in %d of 400 seeds (want 20 or more), and the files took %d forms (want 10 or more)", round+1, differ[round], len(kinds[round]))
		}
	}
}

// Verifies: [holes-ordered] [holes-append-prefix] [data-writeback]
// Fails if: with holes certain (HoleProb 1), in either mode, a crash
// changes another file's synced data (b), or a synced page of a that
// nothing overwrote since; or leaves, of the four bytes a's unsynced
// append added, anything but none, the first page or both (a page of
// zeros inside the size, the second page without the first: what
// disk.holes did before it was narrowed to what ext4's data=ordered and
// XFS do); or, against vacuity, no seed keeps an appended page while the
// earlier unsynced overwrite of a's first page is lost. With
// disk.data-writeback certain instead: fails if no seed leaves a page of
// zeros inside a's size. With neither, in either mode: fails if any seed
// leaves either of those.
// (testPage is 2: a is pages "AA" "AA", overwritten "pq" at 0 and
// appended "xy" "zw".)
func TestHolesOrderedKeepSynced(t *testing.T) {
	ops := []fop{
		{k: kCreate, name: "a"}, {k: kCreate, name: "b"}, {k: kSyncDir, name: "."},
		{k: kWrite, name: "a", data: "AAAA"}, {k: kSync, name: "a"},
		{k: kWrite, name: "b", data: "BBBB"}, {k: kSync, name: "b"},
		{k: kWrite, name: "a", data: "pq", over: true},
		{k: kWrite, name: "a", data: "xyzw"},
	}
	// reordered: seeds that kept an appended page without the earlier
	// overwrite; zeros: seeds with a page of zeros inside a's size.
	run := func(o testOpts) (reordered, zeros int) {
		what := fmt.Sprintf("%s, holes %v, data-writeback %v", modeName(o.Ordered), o.HoleProb, o.WritebackProb)
		for s := range uint64(400) {
			got, _ := playDisk(t, ops, s, o)
			// got is "a=...;b=..."
			var a, b string
			for _, part := range strings.Split(got, ";") {
				name, content, _ := strings.Cut(part, "=")
				switch name {
				case "a":
					a = content
				case "b":
					b = content
				}
			}
			if b != "BBBB" {
				t.Fatalf("%s, seed %d: b is %q, want its synced BBBB", what, s, b)
			}
			if len(a) < 4 || a[2:4] != "AA" {
				t.Fatalf("%s, seed %d: a is %q, want its synced second page AA, which nothing overwrote", what, s, a)
			}
			head, tail := a[:2], a[4:]
			if head != "AA" && head != "pq" && head != "pA" { // "pA": the overwrite torn
				t.Fatalf("%s, seed %d: a starts %q, which no write-back leaves", what, s, head)
			}
			// The cut and a tear leave a prefix of xyzw; holes one cut at a
			// page; data=writeback the written size with each page written
			// back or not (zeros past the synced end).
			prefix := map[string]bool{"": true, "x": true, "xy": true, "xyz": true, "xyzw": true}
			zero := map[string]bool{"\x00\x00zw": true, "xy\x00\x00": true, "\x00\x00\x00\x00": true}
			switch {
			case zero[tail]:
				zeros++
				if o.WritebackProb == 0 {
					t.Fatalf("%s, seed %d: a's appended part is %q: zeros inside the size, which only disk.data-writeback leaves", what, s, tail)
				}
			case !prefix[tail]:
				t.Fatalf("%s, seed %d: a's appended part is %q, which no write-back leaves", what, s, tail)
			case o.HoleProb == 1 && len(tail)%2 != 0:
				t.Fatalf("%s, seed %d: a's appended part is %q, want it cut at a page", what, s, tail)
			}
			if head == "AA" && tail != "" && !zero[tail] {
				reordered++
			}
		}
		return reordered, zeros
	}
	for _, ordered := range []bool{false, true} {
		if n, _ := run(testOpts{Ordered: ordered, HoleProb: 1}); n == 0 {
			t.Fatalf("%s, holes 1: no seed of 400 kept an appended page without the earlier overwrite", modeName(ordered))
		}
		if _, z := run(testOpts{Ordered: ordered, WritebackProb: 1}); z == 0 {
			t.Fatalf("%s, data-writeback 1: no seed of 400 left a page of zeros inside a's size", modeName(ordered))
		}
		if n, z := run(testOpts{Ordered: ordered}); n != 0 || z != 0 {
			t.Fatalf("%s, neither fault: %d seeds kept an appended page without the earlier overwrite, %d left zeros inside the size", modeName(ordered), n, z)
		}
	}
}

func modeName(ordered bool) string {
	if ordered {
		return "ordered"
	}
	return "harsh"
}

// Verifies: [crash-is-legal], [sync-is-durable], [behaves-like-os], [link-is-a-dir-change], [fsync-keeps-path], [torn-at-pages]
// Fails if: a crash leaves a state the rules don't allow (including losing
// synced data or names, a name of a file whose Sync returned (or, with
// disk.fsync-strict, keeping one the model doesn't), a link whose
// directory wasn't synced where the model doesn't keep it, a link's data
// the file's own rules lost, or a write torn anywhere but at a page
// boundary of what it overwrote, unless disk.torn-bytes is on), in
// either mode.
func TestCrashIsLegal(t *testing.T) {
	for _, v := range crashVariants {
		r := rand.New(rand.NewPCG(42, 1))
		for i := range shortOr(400, 2000) {
			ops := gen(r, 1+r.IntN(10))
			for s := range uint64(3) {
				got, legal := playDisk(t, ops, uint64(i)*8+s, v.opts)
				if !legal[got] {
					t.Fatalf("%s: after %v and a crash, %q isn't legal; legal:\n  %s", v.name, ops, got, strings.Join(slices.Sorted(maps.Keys(legal)), "\n  "))
				}
			}
		}
	}
}

// crashVariants are the disks TestCrashIsLegal and TestCrashExplores
// hold to the model: each mode as it is by default, and with the faults
// that give an fsync and a tear their strict-POSIX meaning.
var crashVariants = []struct {
	name string
	opts testOpts
}{
	{"harsh", testOpts{}},
	{"ordered", testOpts{Ordered: true}},
	{"harsh, fsync-strict", testOpts{StrictFsync: true}},
	{"harsh, torn-bytes", testOpts{TornBytesProb: 0.5}},
	{"ordered, torn-bytes", testOpts{Ordered: true, TornBytesProb: 0.5}},
}

// Verifies: [crash-explores], [link-is-a-dir-change]
// Fails if: some legal crash state never happens (an unsynced link lost
// among them: at least 10 explored sequences make one): a fake kinder
// than a real disk passes the test above and fails this one.
func TestCrashExplores(t *testing.T) {
	for _, v := range crashVariants {
		r := rand.New(rand.NewPCG(7, 1))
		checked, withLink := 0, 0
		for range 300 {
			ops := gen(r, 1+r.IntN(5))
			_, legal := playDisk(t, ops, 0, v.opts)
			if len(legal) > 16 {
				continue
			}
			checked++
			if slices.ContainsFunc(ops, func(o fop) bool { return o.k == kLink }) {
				withLink++
			}
			seen := map[string]bool{}
			for s := uint64(1); s <= 3000 && len(seen) < len(legal); s++ {
				got, _ := playDisk(t, ops, s, v.opts)
				seen[got] = true
			}
			for o := range legal {
				if !seen[o] {
					t.Fatalf("%s: after %v, legal state %q never happened in 3000 seeds (saw %v)", v.name, ops, o, slices.Sorted(maps.Keys(seen)))
				}
			}
		}
		if checked < 100 {
			t.Fatalf("%s: only %d sequences small enough to explore", v.name, checked)
		}
		if withLink < 10 {
			t.Fatalf("%s: only %d explored sequences have a link", v.name, withLink)
		}
	}
}

// The model must be able to tell modes apart: ordered outcomes are a
// subset of harsh ones, and strictly smaller for some sequence.
func TestModesDiffer(t *testing.T) {
	ops := []fop{{k: kCreate, name: "a"}, {k: kCreate, name: "b"}, {k: kWrite, name: "a", data: "x"}, {k: kWrite, name: "b", data: "y"}}
	harsh, ordered := newModel(false), newModel(true)
	for _, o := range ops {
		harsh.do(o)
		ordered.do(o)
	}
	h, o := harsh.legal(), ordered.legal()
	for s := range o {
		if !h[s] {
			t.Fatalf("ordered state %q isn't a harsh one", s)
		}
	}
	if len(o) >= len(h) {
		t.Fatalf("ordered %d states, harsh %d: want fewer", len(o), len(h))
	}
}

// playKill plays ops, then kills the disk's machine (or, with power,
// crashes it), reads the disk, restarts the machine and crashes it again
// (a power loss): what the disk held live before, after the kill, and
// after the later power loss; and the states a power loss after ops may
// leave. A handle opened before the kill must be stale after it.
func playKill(t *testing.T, ops []fop, seed uint64, ordered, power bool) (live, afterKill, afterPower string, legal map[string]bool) {
	t.Helper()
	m := newModel(ordered)
	var failure error
	o := testOpts{Ordered: ordered, TornWriteProb: 0.5}
	sim := newSim(seed, o)
	disk := sim.AddMachine("disk", simworld.MachineOptions{Disk: o.disk()})
	read := func(fsys dst.FS, check func(error)) string {
		ns := map[string]*obj{}
		cont := map[*obj]string{}
		for _, n := range files {
			b, err := dst.ReadFile(fsys, n)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			check(err)
			o := &obj{}
			ns[n], cont[o] = o, string(b)
		}
		return render(ns, func(o *obj) string { return cont[o] })
	}
	res := sim.Run(func(*dst.World) {
		fsys := disk.World.FS()
		check := func(err error) {
			if err != nil && failure == nil {
				failure = err
			}
		}
		check(fsys.Mkdir("d", 0o755))
		check(dst.SyncDir(fsys, "."))
		for _, o := range ops {
			switch o.k {
			case kCreate:
				f, err := fsys.OpenFile(o.name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
				check(err)
				if err == nil {
					f.Close()
				}
			case kWrite, kTrunc, kSync:
				f, err := fsys.OpenFile(o.name, os.O_WRONLY|os.O_APPEND, 0)
				check(err)
				switch o.k {
				case kWrite:
					err = writeOp(fsys, f, o)
				case kTrunc:
					err = f.Truncate(int64(o.size))
				default:
					err = f.Sync()
				}
				check(err)
				f.Close()
			case kSyncDir:
				check(dst.SyncDir(fsys, o.name))
			case kRename:
				check(fsys.Rename(o.name, o.to))
			case kRemove:
				check(fsys.Remove(o.name))
			case kLink:
				check(dst.Link(fsys, o.name, o.to))
			}
			m.do(o)
		}
		legal = m.legal()
		live = render(m.live, func(o *obj) string { return m.liveData[o] })
		held, _ := fsys.OpenFile(".", os.O_RDONLY, 0)
		if power {
			disk.Crash()
		} else {
			disk.Kill()
		}
		afterKill = read(fsys, check)
		disk.PowerOn()
		disk.Crash()
		afterPower = read(fsys, check)
		held.ReadDir(-1) // a dead process's handle: the run fails here
		check(errors.New("a handle opened before the crash was used, and the run went on"))
	})
	var esc *sched.EscapeError
	if !errors.As(res.Err, &esc) || !strings.Contains(esc.Error(), "used after that process's") {
		t.Fatalf("%v: a handle opened before the crash, used after it: %v, want an EscapeError", ops, res.Err)
	}
	if failure != nil {
		t.Fatalf("%v: %v", ops, failure)
	}
	return live, afterKill, afterPower, legal
}

// Verifies: [kill-keeps-cache]
// Fails if: after a kill the disk doesn't read exactly as it did live
// (something written was lost, or a handle survived); or a power loss
// after the kill leaves an illegal state, or never loses anything (the
// kill made everything durable). The negative case: a power-loss crash in
// the kill's place differs from the live state on some seed, so a kill
// that behaved like one would fail.
func TestKillKeepsCache(t *testing.T) {
	for _, ordered := range []bool{false, true} {
		r := rand.New(rand.NewPCG(11, 1))
		lostLater, powerDiffers := 0, 0
		for i := range 500 {
			ops := gen(r, 1+r.IntN(10))
			seed := uint64(i)
			live, afterKill, afterPower, legal := playKill(t, ops, seed, ordered, false)
			if afterKill != live {
				t.Fatalf("%s: after %v and a kill, the disk reads %q; live it was %q", modeName(ordered), ops, afterKill, live)
			}
			if !legal[afterPower] {
				t.Fatalf("%s: after %v, a kill, then a power loss: %q isn't a legal crash state", modeName(ordered), ops, afterPower)
			}
			if afterPower != live {
				lostLater++
			}
			if pl, afterCrash, _, _ := playKill(t, ops, seed, ordered, true); afterCrash != pl {
				powerDiffers++
			}
		}
		if lostLater == 0 {
			t.Errorf("%s: a power loss after a kill never lost anything in 500 sequences: the kill made writes durable", modeName(ordered))
		}
		if powerDiffers == 0 {
			t.Errorf("%s: negative case: a power loss in the kill's place never differed from the live state", modeName(ordered))
		}
		t.Logf("%s: 500 sequences; a later power loss lost something in %d, a power loss instead of the kill in %d", modeName(ordered), lostLater, powerDiffers)
	}
}

// Verifies: [lock-dies-with-process]
// Fails if: a lock survives a crash or a kill of its holder's machine; or
// something else releases it (the negative: while the machine lives, the
// lock stays held, and a dead holder's unlock doesn't release the lock
// the next incarnation took).
func TestLockDiesWithProcess(t *testing.T) {
	for _, kill := range []bool{false, true} {
		sim := simworld.New(simworld.Options{Seed: 1})
		disk := sim.AddMachine("disk", simworld.MachineOptions{})
		var failure error
		check := func(cond bool, format string, args ...any) {
			if !cond && failure == nil {
				failure = fmt.Errorf(format, args...)
			}
		}
		res := sim.Run(func(*dst.World) {
			fsys := disk.World.FS()
			oldUnlock, err := dst.LockFile(fsys, "LOCK")
			check(err == nil, "lock: %v", err)
			// The lock file survives the crash too, so both incarnations
			// lock the same file.
			check(dst.SyncDir(fsys, ".") == nil, "sync dir")
			_, err = dst.LockFile(fsys, "LOCK")
			check(errors.Is(err, dst.ErrLocked), "while held, before any crash: %v, want ErrLocked", err)
			if kill {
				disk.Kill()
			} else {
				disk.Crash()
			}
			disk.PowerOn()
			newUnlock, err := dst.LockFile(fsys, "LOCK")
			check(err == nil, "after the holder's machine died, lock: %v", err)
			check(oldUnlock() == nil, "the dead holder's unlock failed")
			_, err = dst.LockFile(fsys, "LOCK")
			check(errors.Is(err, dst.ErrLocked), "the dead holder's unlock released the new holder's lock: %v", err)
			check(newUnlock() == nil, "unlock failed")
			_, err = dst.LockFile(fsys, "LOCK")
			check(err == nil, "after unlock: %v", err)
		})
		if res.Err != nil {
			t.Fatal(res.Err)
		}
		if failure != nil {
			t.Fatalf("kill %v: %v", kill, failure)
		}
	}
}

// Verifies: [dirs-unordered], [crash-is-legal], [crash-explores],
// [sync-is-durable] (harsh mode with UnorderedDirs)
// Fails if: with UnorderedDirs, a crash leaves a state the per-name rules
// don't allow (a name's later change kept after an earlier one was
// dropped, half a rename, a change a directory Sync covered lost), or
// some state they allow never happens; or, against vacuity, no explored
// sequence has a state only unordered directory changes allow.
func TestCrashDirsUnordered(t *testing.T) {
	r := rand.New(rand.NewPCG(42, 3))
	for i := range shortOr(400, 2000) {
		ops := gen(r, 1+r.IntN(10))
		for s := range uint64(3) {
			got, legal := playDirs(t, ops, uint64(i)*8+s)
			if !legal[got] {
				t.Fatalf("dirs unordered: after %v and a crash, %q isn't legal; legal:\n  %s", ops, got, strings.Join(slices.Sorted(maps.Keys(legal)), "\n  "))
			}
		}
	}
	r = rand.New(rand.NewPCG(7, 3))
	checked, dirsOnly := 0, 0
	for range 300 {
		ops := gen(r, 1+r.IntN(5))
		_, legal := playDirs(t, ops, 0)
		if len(legal) > 16 {
			continue
		}
		checked++
		_, prefixOnly := play(t, ops, 0, false)
		if len(legal) > len(prefixOnly) {
			dirsOnly++
		}
		seen := map[string]bool{}
		for s := uint64(1); s <= 3000 && len(seen) < len(legal); s++ {
			got, _ := playDirs(t, ops, s)
			seen[got] = true
		}
		for o := range legal {
			if !seen[o] {
				t.Fatalf("dirs unordered: after %v, legal state %q never happened in 3000 seeds (saw %v)", ops, o, slices.Sorted(maps.Keys(seen)))
			}
		}
	}
	if checked < 100 || dirsOnly < 10 {
		t.Fatalf("dirs unordered: %d sequences explored, %d with states only unordered directory changes allow; want at least 100 and 10", checked, dirsOnly)
	}
}

// Verifies: [dirs-unordered]
// Fails if: with UnorderedDirs, no seed of 400 keeps a later create (b)
// and drops an earlier one (a), or none loses a create in "." that came
// before a synced directory d's change (a Sync of d is a barrier for d
// only); or a Sync of d ever loses d's change; or a rename across
// directories ever survives on one name only. And without UnorderedDirs,
// in either mode, a seed ever keeps b without a, or (harsh) loses a after
// d's Sync.
func TestDirsUnorderedKeepsLater(t *testing.T) {
	exists := func(got, name string) bool {
		return slices.ContainsFunc(strings.Split(got, ";"), func(p string) bool { return strings.HasPrefix(p, name+"=") })
	}
	creates := []fop{{k: kCreate, name: "a"}, {k: kCreate, name: "b"}}
	barrier := []fop{{k: kCreate, name: "a"}, {k: kCreate, name: "d/c"}, {k: kSyncDir, name: "d"}}
	rename := []fop{{k: kCreate, name: "a"}, {k: kWrite, name: "a", data: "x"}, {k: kSync, name: "a"}, {k: kSyncDir, name: "."}, {k: kRename, name: "a", to: "d/c"}}
	type outcome struct{ laterOnly, lostBeforeBarrier int }
	run := func(play func(ops []fop, seed uint64) string) (o outcome) {
		for s := range uint64(400) {
			if got := play(creates, s); exists(got, "b") && !exists(got, "a") {
				o.laterOnly++
			}
			got := play(barrier, s)
			if !exists(got, "d/c") {
				t.Fatalf("seed %d: after %v, d/c is gone (%q): d's Sync covered it", s, barrier, got)
			}
			if !exists(got, "a") {
				o.lostBeforeBarrier++
			}
			if got := play(rename, s); exists(got, "a") == exists(got, "d/c") {
				t.Fatalf("seed %d: after %v, %q: the rename survived on one name or neither file is there", s, rename, got)
			}
		}
		return o
	}
	dirs := run(func(ops []fop, seed uint64) string { got, _ := playDirs(t, ops, seed); return got })
	if dirs.laterOnly == 0 || dirs.lostBeforeBarrier == 0 {
		t.Fatalf("dirs unordered: of 400 seeds, %d kept b without a and %d lost a across d's Sync; want some of each", dirs.laterOnly, dirs.lostBeforeBarrier)
	}
	t.Logf("dirs unordered: of 400 seeds, %d kept b without a, %d lost a across d's Sync", dirs.laterOnly, dirs.lostBeforeBarrier)
	for _, ordered := range []bool{false, true} {
		o := run(func(ops []fop, seed uint64) string { got, _ := play(t, ops, seed, ordered); return got })
		if o.laterOnly != 0 || o.lostBeforeBarrier != 0 {
			t.Fatalf("%s: of 400 seeds, %d kept b without a and %d lost a across d's Sync; want none", modeName(ordered), o.laterOnly, o.lostBeforeBarrier)
		}
	}
	// Ordered ignores UnorderedDirs: its journal orders everything.
	for s := range uint64(400) {
		if got, _ := playDisk(t, creates, s, testOpts{Ordered: true, UnorderedDirs: true}); exists(got, "b") && !exists(got, "a") {
			t.Fatalf("ordered with UnorderedDirs, seed %d: kept b without a (%q)", s, got)
		}
	}
}

// Verifies: [holes-once-per-file]
// Fails if: in Ordered mode with disk.holes at 0.5, a crash of a file
// never synced, holding 200 unsynced writes, reports more than one file
// with holes, or holes in fewer than a fifth or more than four fifths of
// 100 seeds (a decision drawn per write: 1-0.5^200, every seed).
func TestHolesOncePerFile(t *testing.T) {
	re := regexp.MustCompile(`files with holes=(\d+)`)
	holed := 0
	for seed := range uint64(100) {
		var lines []string
		o := testOpts{Ordered: true, HoleProb: 0.5}
		sim := simworld.New(simworld.Options{Seed: seed, Faults: mix(o), Logf: func(format string, args ...any) {
			lines = append(lines, fmt.Sprintf(format, args...))
		}})
		disk := sim.AddMachine("disk", simworld.MachineOptions{Disk: o.disk()})
		res := sim.Run(func(*dst.World) {
			fsys := disk.World.FS()
			f, _ := fsys.OpenFile("a", os.O_CREATE|os.O_RDWR, 0o644)
			dst.SyncDir(fsys, ".")
			for i := range 200 {
				f.Write([]byte(fmt.Sprintf("%07d\n", i)))
			}
			disk.Crash()
			disk.PowerOn()
		})
		if res.Err != nil {
			t.Fatal(res.Err)
		}
		n := -1
		for _, l := range lines {
			if m := re.FindStringSubmatch(l); m != nil {
				n, _ = strconv.Atoi(m[1])
			}
		}
		if n < 0 || n > 1 {
			t.Fatalf("seed %d: the crash reported %d files with holes, want 0 or 1 (one file); log:\n%s", seed, n, strings.Join(lines, "\n"))
		}
		holed += n
	}
	if holed < 20 || holed > 80 {
		t.Errorf("holes in %d of 100 seeds at disk.holes 0.5: want about half", holed)
	}
}

// shortOr is short under -short (CI's -race pass), else full: how many
// operation sequences a crash test plays, its -short form still failing
// on the law's hand-breaks.
func shortOr(short, full int) int {
	if testing.Short() {
		return short
	}
	return full
}
