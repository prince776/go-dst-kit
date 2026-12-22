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
