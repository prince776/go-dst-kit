package simfs

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/prince776/go-dst-kit/platform"
	"github.com/prince776/go-dst-kit/platform/platformtest"
	"github.com/prince776/go-dst-kit/sim"
)

// Verifies: [read-your-writes]
func TestContract(t *testing.T) {
	platformtest.TestFS(t, func(*testing.T) platform.FS { return New(sim.NewRand(1)) })
}

// ---- a reference model of what POSIX allows, written independently ----

type opKind int

const (
	opCreate opKind = iota
	opWrite
	opTrunc
	opSync
	opSyncDir
	opRename
	opRemove
)

type fop struct {
	k        opKind
	name, to string
	data     string
	size     int
}

func (o fop) String() string {
	switch o.k {
	case opCreate:
		return "create " + o.name
	case opWrite:
		return fmt.Sprintf("write %s %q", o.name, o.data)
	case opTrunc:
		return fmt.Sprintf("truncate %s %d", o.name, o.size)
	case opSync:
		return "sync " + o.name
	case opSyncDir:
		return "syncdir"
	case opRename:
		return "rename " + o.name + " " + o.to
	default:
		return "remove " + o.name
	}
}

// refFile is one file object: its contents at its last sync, and the data
// operations since.
type refFile struct {
	synced  string
	pending []fop
}

type refDirOp struct {
	op   fop
	file *refFile
}

// ref tracks the live state and enough history to list legal crash
// outcomes.
type ref struct {
	live      map[string]*refFile
	liveData  map[*refFile]string
	syncedDir map[string]*refFile
	pendDir   []refDirOp
	// ordered is every unsynced operation, data and directory, in issue
	// order: what an ordered disk writes back first.
	ordered []ordEntry
}

// ordEntry is one unsynced operation: a data op on file, or a directory op.
type ordEntry struct {
	dir  bool
	op   fop
	file *refFile
}

func newRef() *ref {
	return &ref{live: map[string]*refFile{}, liveData: map[*refFile]string{}, syncedDir: map[string]*refFile{}}
}

func applyData(s string, o fop) string {
	if o.k == opWrite {
		return s + o.data
	}
	if o.size < len(s) {
		return s[:o.size]
	}
	return s
}

func (r *ref) do(o fop) {
	switch o.k {
	case opCreate:
		f := &refFile{}
		r.live[o.name] = f
		r.liveData[f] = ""
		r.pendDir = append(r.pendDir, refDirOp{o, f})
		r.ordered = append(r.ordered, ordEntry{dir: true, op: o, file: f})
	case opWrite, opTrunc:
		f := r.live[o.name]
		f.pending = append(f.pending, o)
		r.ordered = append(r.ordered, ordEntry{op: o, file: f})
		r.liveData[f] = applyData(r.liveData[f], o)
	case opSync:
		f := r.live[o.name]
		f.synced, f.pending = r.liveData[f], nil
		r.ordered = slices.DeleteFunc(r.ordered, func(e ordEntry) bool { return !e.dir && e.file == f })
	case opSyncDir:
		r.ordered = slices.DeleteFunc(r.ordered, func(e ordEntry) bool { return e.dir })
		for _, d := range r.pendDir {
			applyRefDir(r.syncedDir, d)
		}
		r.pendDir = nil
	case opRename:
		f := r.live[o.name]
		delete(r.live, o.name)
		r.live[o.to] = f
		r.pendDir = append(r.pendDir, refDirOp{o, f})
		r.ordered = append(r.ordered, ordEntry{dir: true, op: o, file: f})
	case opRemove:
		delete(r.live, o.name)
		r.pendDir = append(r.pendDir, refDirOp{o, nil})
		r.ordered = append(r.ordered, ordEntry{dir: true, op: o})
	}
}

func applyRefDir(dir map[string]*refFile, d refDirOp) {
	switch d.op.k {
	case opCreate:
		dir[d.op.name] = d.file
	case opRename:
		if dir[d.op.name] == d.file {
			delete(dir, d.op.name)
		}
		dir[d.op.to] = d.file
	case opRemove:
		delete(dir, d.op.name)
	}
}

// contents lists what a file may hold after a crash: its synced contents
// plus any prefix of its pending operations, where the first operation
// not kept, if it's an append of 2+ bytes, may survive as a strict prefix.
func (f *refFile) contents() []string {
	var out []string
	for j := 0; j <= len(f.pending); j++ {
		s := f.synced
		for _, o := range f.pending[:j] {
			s = applyData(s, o)
		}
		out = append(out, s)
		if j < len(f.pending) && f.pending[j].k == opWrite {
			d := f.pending[j].data
			for n := 1; n < len(d); n++ {
				out = append(out, s+d[:n])
			}
		}
	}
	return out
}

// legal lists every legal state after a crash, rendered by render.
func (r *ref) legal() map[string]bool {
	out := map[string]bool{}
	for k := 0; k <= len(r.pendDir); k++ {
		dir := maps.Clone(r.syncedDir)
		for _, d := range r.pendDir[:k] {
			applyRefDir(dir, d)
		}
		names := slices.Sorted(maps.Keys(dir))
		var rec func(i int, acc []string)
		rec = func(i int, acc []string) {
			if i == len(names) {
				out[strings.Join(acc, ";")] = true
				return
			}
			for _, c := range dir[names[i]].contents() {
				rec(i+1, append(acc, names[i]+"="+c))
			}
		}
		rec(0, nil)
	}
	return out
}

// legalOrdered lists every legal state after a crash of an ordered disk:
// the synced state plus one prefix of all unsynced operations in issue
// order, where the first lost operation, if it's an append of 2+ bytes,
// may survive as a strict prefix.
func (r *ref) legalOrdered() map[string]bool {
	out := map[string]bool{}
	for k := 0; k <= len(r.ordered); k++ {
		dir := maps.Clone(r.syncedDir)
		data := map[*refFile]string{}
		get := func(f *refFile) string {
			if s, ok := data[f]; ok {
				return s
			}
			return f.synced
		}
		for _, e := range r.ordered[:k] {
			if e.dir {
				applyRefDir(dir, refDirOp{e.op, e.file})
			} else {
				data[e.file] = applyData(get(e.file), e.op)
			}
		}
		emit := func(torn *refFile, tail string) {
			var parts []string
			for _, n := range slices.Sorted(maps.Keys(dir)) {
				c := get(dir[n])
				if dir[n] == torn {
					c += tail
				}
				parts = append(parts, n+"="+c)
			}
			out[strings.Join(parts, ";")] = true
		}
		emit(nil, "")
		if k < len(r.ordered) && !r.ordered[k].dir && r.ordered[k].op.k == opWrite {
			d := r.ordered[k].op.data
			for n := 1; n < len(d); n++ {
				emit(r.ordered[k].file, d[:n])
			}
		}
	}
	return out
}

func render(f *FS) string {
	var parts []string
	for _, n := range slices.Sorted(maps.Keys(f.live)) {
		b, _ := f.ReadFile(n)
		parts = append(parts, n+"="+string(b))
	}
	return strings.Join(parts, ";")
}

// ---- generating operation sequences ----

var names = []string{"a", "b"}

// genOps returns a random valid sequence of n operations.
func genOps(r *sim.Rand, n int) []fop {
	m := newRef()
	var ops []fop
	for len(ops) < n {
		name := names[r.Intn(len(names))]
		other := names[1-slices.Index(names, name)]
		_, exists := m.live[name]
		var o fop
		switch k := r.Intn(7); {
		case !exists || k == 0:
			o = fop{k: opCreate, name: name}
		case k == 1 || k == 2:
			o = fop{k: opWrite, name: name, data: []string{"x", "yz", "pqr"}[r.Intn(3)]}
		case k == 3:
			o = fop{k: opTrunc, name: name, size: r.Intn(3)}
		case k == 4:
			if r.Bool() {
				o = fop{k: opSync, name: name}
			} else {
				o = fop{k: opSyncDir}
			}
		case k == 5:
			o = fop{k: opRename, name: name, to: other}
		default:
			o = fop{k: opRemove, name: name}
		}
		m.do(o)
		ops = append(ops, o)
	}
	return ops
}

// play runs ops against a fresh FS, checking the live view after each
// one, and returns the FS and the reference model.
func play(t *testing.T, ops []fop, seed uint64, torn float64) (*FS, *ref, map[string]platform.File) {
	return playMode(t, ops, seed, torn, false)
}

func playMode(t *testing.T, ops []fop, seed uint64, torn float64, ordered bool) (*FS, *ref, map[string]platform.File) {
	t.Helper()
	f := New(sim.NewRand(seed))
	f.TornWriteProb = torn
	f.Ordered = ordered
	m := newRef()
	h := map[string]platform.File{}
	for _, o := range ops {
		var err error
		switch o.k {
		case opCreate:
			h[o.name], err = f.Create(o.name)
		case opWrite:
			_, err = h[o.name].Write([]byte(o.data))
		case opTrunc:
			err = h[o.name].Truncate(int64(o.size))
		case opSync:
			err = h[o.name].Sync()
		case opSyncDir:
			err = f.SyncDir()
		case opRename:
			err = f.Rename(o.name, o.to)
			h[o.to] = h[o.name]
			delete(h, o.name)
		case opRemove:
			err = f.Remove(o.name)
			delete(h, o.name)
		}
		if err != nil {
			t.Fatalf("%v: %v (ops %v)", o, err, ops)
		}
		m.do(o)
		// [read-your-writes]
		for _, n := range names {
			lf, want := m.live[n]
			if f.Exists(n) != want {
				t.Fatalf("after %v: Exists(%s) = %v, want %v (ops %v)", o, n, !want, want, ops)
			}
			if want {
				got, _ := f.ReadFile(n)
				if string(got) != m.liveData[lf] {
					t.Fatalf("after %v: ReadFile(%s) = %q, want %q (ops %v)", o, n, got, m.liveData[lf], ops)
				}
			}
		}
	}
	return f, m, h
}

// Verifies: [read-your-writes], [sync-is-durable], [syncdir-is-durable], [rename-is-atomic]
func TestLaw_CrashKeepsAPrefix(t *testing.T) {
	r := sim.NewRand(42)
	for i := range 4000 {
		ops := genOps(r, 1+r.Intn(10))
		for s := range uint64(4) {
			f, m, _ := play(t, ops, uint64(i)*16+s, 0.5)
			legal := m.legal()
			f.Crash()
			if got := render(f); !legal[got] {
				t.Fatalf("after %v and a crash, state %q isn't legal; legal: %v", ops, got, keys(legal))
			}
		}
	}
}

// TestLaw_CrashExplores checks the other direction: every legal outcome
// actually happens for some seed. A fake that is kinder than POSIX (that
// never loses unsynced data, never tears a write, never drops an unsynced
// rename) passes the test above and fails this one.
//
// Verifies: [crash-keeps-a-prefix]
func TestLaw_CrashExplores(t *testing.T) {
	r := sim.NewRand(7)
	checked := 0
	for range 300 {
		ops := genOps(r, 1+r.Intn(5))
		_, m, _ := play(t, ops, 0, 0.5)
		legal := m.legal()
		if len(legal) > 16 {
			continue
		}
		checked++
		seen := map[string]bool{}
		for s := range uint64(3000) {
			f, _, _ := play(t, ops, s, 0.5)
			f.Crash()
			seen[render(f)] = true
			if len(seen) == len(legal) {
				break
			}
		}
		for o := range legal {
			if !seen[o] {
				t.Fatalf("after %v, the legal crash outcome %q never happened in 3000 seeds (saw %v)", ops, o, keys(seen))
			}
		}
	}
	if checked < 100 {
		t.Fatalf("only %d sequences small enough to explore", checked)
	}
}

// An ordered crash must also be a legal POSIX crash: Ordered only takes
// outcomes away.
func TestLaw_OrderedKeepsAGlobalPrefix(t *testing.T) {
	r := sim.NewRand(43)
	for i := range 4000 {
		ops := genOps(r, 1+r.Intn(10))
		for s := range uint64(4) {
			f, m, _ := playMode(t, ops, uint64(i)*16+s, 0.5, true)
			ordered, posix := m.legalOrdered(), m.legal()
			f.Crash()
			got := render(f)
			if !ordered[got] {
				t.Fatalf("after %v and an ordered crash, state %q isn't a global prefix; legal: %v", ops, got, keys(ordered))
			}
			if !posix[got] {
				t.Fatalf("after %v, ordered outcome %q isn't even legal POSIX", ops, got)
			}
		}
	}
}

func TestLaw_OrderedExplores(t *testing.T) {
	r := sim.NewRand(8)
	checked := 0
	for range 300 {
		ops := genOps(r, 1+r.Intn(6))
		_, m, _ := playMode(t, ops, 0, 0.5, true)
		legal := m.legalOrdered()
		checked++
		seen := map[string]bool{}
		for s := range uint64(2000) {
			f, _, _ := playMode(t, ops, s, 0.5, true)
			f.Crash()
			seen[render(f)] = true
			if len(seen) == len(legal) {
				break
			}
		}
		for o := range legal {
			if !seen[o] {
				t.Fatalf("after %v, the legal ordered outcome %q never happened in 2000 seeds (saw %v)", ops, o, keys(seen))
			}
		}
	}
	if checked < 100 {
		t.Fatalf("only %d sequences explored", checked)
	}
}

func TestLaw_CrashIsDeterministic(t *testing.T) {
	r := sim.NewRand(11)
	for i := range 3000 {
		// Many files, so a map-order dependence would show.
		ops := genOps(r, 4+r.Intn(12))
		a, _, _ := play(t, ops, uint64(i), 0.5)
		b, _, _ := play(t, ops, uint64(i), 0.5)
		for _, f := range []*FS{a, b} {
			for j := range 6 {
				h, _ := f.Create(fmt.Sprintf("f%d", j))
				h.Write([]byte("0123456789"))
			}
		}
		a.Crash()
		b.Crash()
		if ra, rb := renderAll(a), renderAll(b); ra != rb {
			t.Fatalf("same seed and ops, different crash outcomes:\n%s\n%s", ra, rb)
		}
	}
}

func renderAll(f *FS) string {
	var parts []string
	for _, n := range slices.Sorted(maps.Keys(f.live)) {
		b, _ := f.ReadFile(n)
		parts = append(parts, n+"="+string(b))
	}
	return strings.Join(parts, ";")
}

func TestLaw_HandlesGoStale(t *testing.T) {
	f := New(sim.NewRand(1))
	h, _ := f.Create("a")
	h2, _ := f.Create("b")
	f.Crash()
	if _, err := h.Write([]byte("x")); !errors.Is(err, ErrStale) {
		t.Fatalf("Write after crash: %v, want ErrStale", err)
	}
	for name, err := range map[string]error{"Sync": h.Sync(), "Truncate": h.Truncate(0), "Close": h2.Close()} {
		if !errors.Is(err, ErrStale) {
			t.Fatalf("%s after crash: %v, want ErrStale", name, err)
		}
	}
	// A handle opened after the crash works.
	g, _ := f.Create("c")
	if _, err := g.Write([]byte("ok")); err != nil {
		t.Fatalf("Write on a new handle: %v", err)
	}
}

func TestLaw_PowerLossChangesNothing(t *testing.T) {
	r := sim.NewRand(3)
	for i := range 2000 {
		ops := genOps(r, 2+r.Intn(8))
		// Run all but the last op normally, then the last one with power
		// loss certain (if it's an I/O call that can lose power).
		last := ops[len(ops)-1]
		if last.k != opWrite && last.k != opSync && last.k != opSyncDir {
			continue
		}
		f, m, h := play(t, ops[:len(ops)-1], uint64(i), 0.5)
		before := render(f)
		legal := m.legal()
		f.IOCrashProb = 1
		func() {
			defer func() {
				if p := recover(); p != ErrPowerLoss {
					t.Fatalf("%v with IOCrashProb=1: recovered %v, want ErrPowerLoss", last, p)
				}
			}()
			switch last.k {
			case opWrite:
				h[last.name].Write([]byte(last.data))
			case opSync:
				h[last.name].Sync()
			case opSyncDir:
				f.SyncDir()
			}
		}()
		if got := render(f); got != before {
			t.Fatalf("interrupted %v changed the live state: %q -> %q", last, before, got)
		}
		f.IOCrashProb = 0
		f.Crash()
		if got := render(f); !legal[got] {
			t.Fatalf("crash after interrupted %v: %q isn't legal without it; legal %v", last, got, keys(legal))
		}
	}
}

func TestLaw_NoDurability(t *testing.T) {
	r := sim.NewRand(5)
	for i := range 2000 {
		ops := genOps(r, 1+r.Intn(10))
		f := New(sim.NewRand(uint64(i)))
		f.NoDurability = true
		f.TornWriteProb = 1
		h := map[string]platform.File{}
		for _, o := range ops {
			switch o.k {
			case opCreate:
				h[o.name], _ = f.Create(o.name)
			case opWrite:
				h[o.name].Write([]byte(o.data))
			case opTrunc:
				h[o.name].Truncate(int64(o.size))
			case opRename:
				f.Rename(o.name, o.to)
				h[o.to] = h[o.name]
			case opRemove:
				f.Remove(o.name)
			}
		}
		before := render(f)
		f.Crash()
		if got := render(f); got != before {
			t.Fatalf("NoDurability: crash after %v changed %q to %q", ops, before, got)
		}
	}
}

func TestErrors(t *testing.T) {
	f := New(sim.NewRand(1))
	if _, err := f.OpenAppend("x"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("OpenAppend missing: %v", err)
	}
	h, _ := f.Create("x")
	if err := h.Truncate(-1); err == nil {
		t.Fatal("Truncate(-1) succeeded")
	}
}

func keys(m map[string]bool) []string {
	out := slices.Collect(maps.Keys(m))
	sort.Strings(out)
	return out
}
