//dst:simulated
package maporder

import (
	"maps"
	"slices"
	"sort"
	"strings"

	"github.com/prince776/go-dst-kit/dst"
)

type node struct {
	w     *dst.World
	peers map[string]dst.Chan[int]
}

func (n *node) send(string) { n.w.Sleep(1) }

func (n *node) unsorted() {
	for k := range maps.Keys(n.peers) { // want `range over maps.Keys makes World operations in map order`
		n.send(k)
	}
	for c := range maps.Values(n.peers) { // want `range over maps.Values makes`
		_ = c
		n.w.Sleep(1)
	}
	for k := range maps.All(n.peers) { // want `range over maps.All makes`
		n.send(k)
	}
	for _, k := range slices.Collect(maps.Keys(n.peers)) { // want `range over maps.Keys makes`
		n.send(k)
	}
	keys := slices.Collect(maps.Keys(n.peers))
	for _, k := range keys { // want `range over maps.Keys makes`
		n.send(k)
	}
	var app []string
	app = slices.AppendSeq(app, maps.Keys(n.peers))
	for _, k := range app { // want `range over maps.Keys makes`
		n.send(k)
	}
	seq := maps.Keys(n.peers)
	for k := range seq { // want `range over maps.Keys makes`
		n.send(k)
	}
}

func byName(a, b string) int { return strings.Compare(a, b) }

func sortKeys(k []string) { slices.Sort(k) }

func (n *node) sorted() {
	for _, k := range slices.Sorted(maps.Keys(n.peers)) {
		n.send(k)
	}
	for _, k := range slices.SortedFunc(maps.Keys(n.peers), byName) {
		n.send(k)
	}
	a := slices.Collect(maps.Keys(n.peers))
	slices.Sort(a)
	for _, k := range a {
		n.send(k)
	}
	b := slices.Collect(maps.Keys(n.peers))
	sort.Strings(b)
	for _, k := range b {
		n.send(k)
	}
	c := slices.Collect(maps.Keys(n.peers))
	sort.Slice(c, func(i, j int) bool { return c[i] < c[j] })
	for _, k := range c {
		n.send(k)
	}
	d := slices.Collect(maps.Keys(n.peers))
	sortKeys(d)
	for _, k := range d {
		n.send(k)
	}
	// No World operation: the order reaches nothing.
	total := 0
	for k := range maps.Keys(n.peers) {
		total += len(k)
	}
}

// Slices filled from a map, then acted on.
func (n *node) collected() {
	var ids []string
	for id := range n.peers {
		ids = append(ids, id)
	}
	for _, id := range ids { // want `range over ids \(filled by a range over a map\) makes World operations`
		n.send(id)
	}
	var byKeys []string
	for id := range maps.Keys(n.peers) {
		byKeys = append(byKeys, "p"+id)
	}
	for _, id := range byKeys { // want `range over maps.Keys makes`
		n.send(id)
	}
	sorted := make([]string, 0, len(n.peers))
	for id := range n.peers {
		sorted = append(sorted, id)
	}
	slices.Sort(sorted)
	for _, id := range sorted {
		n.send(id)
	}
	var same []int // the same whatever the order
	for range n.peers {
		same = append(same, 1)
	}
	for range same {
		n.w.Sleep(1)
	}
	total := 0
	for _, id := range ids {
		total += len(id)
	}
	_ = total
}

type starter interface{ Start() }

type namer interface{ Name() string }

type service struct{ w *dst.World }

func (s *service) Start()       { s.w.Sleep(1) }
func (s *service) Name() string { return "s" }

type base struct{ w *dst.World }

func (b *base) Stop(int) { b.w.Sleep(1) }

type derived struct{ base }

func (*derived) Extra() {}

type stopper interface {
	Stop(int)
	Extra()
}

func throughInterfaces(all map[string]starter, names map[string]namer, stops map[string]stopper) {
	for _, s := range all { // want `range over a map makes World operations`
		s.Start()
	}
	for _, s := range stops { // want `range over a map makes World operations`
		s.Stop(1)
	}
	for _, s := range names {
		_ = s.Name()
	}
}

// Implemented elsewhere.
type reactor interface {
	Start() error
	AddPeer(string)
	Name() string
}

func elsewhere(all map[string]reactor) error {
	for _, r := range all { // want `range over a map calls reactor.Start, whose implementations may make World operations`
		if err := r.Start(); err != nil {
			return err
		}
	}
	for _, r := range all { // want `range over a map calls reactor.AddPeer, whose`
		r.AddPeer("p")
	}
	for _, r := range all {
		_ = r.Name()
	}
	return nil
}

// Only what the map holds is called in its order: a logger or a counter
// beside it isn't.
type logger interface{ Infof(string, ...any) }

// Only this package can implement it, and nothing it does is the World's.
type adder interface{ add(int) }

type sum struct{ n int }

func (s *sum) add(v int) { s.n += v }

func beside(l logger, m map[string]int, adders map[string]adder, rs map[string]reactor) {
	for k := range m {
		l.Infof("%s", k)
	}
	for _, a := range adders {
		a.add(1)
	}
	for k := range rs { // want `range over a map calls reactor.AddPeer, whose`
		rs[k].AddPeer("p")
	}
}

func canonical(in []string) []string {
	out := slices.Clone(in)
	slices.Sort(out)
	return out
}

func (n *node) helpers(in []string) {
	var ids []string
	for id := range n.peers {
		ids = append(ids, id)
	}
	ids = canonical(ids)
	for _, id := range ids {
		n.send(id)
	}
	buf := slices.Clone(in)
	for _, id := range buf { // the order of in
		n.send(id)
	}
	buf = buf[:0]
	for id := range n.peers {
		buf = append(buf, id)
	}
	_ = len(buf)
}
