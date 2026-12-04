// Package proving holds the "Proving your checks work" guide's samples.
//
//dst:simulated
package proving

import (
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dst/dstbugs"
)

type node struct {
	w    *dst.World
	f    dst.File
	mu   dst.Mutex
	last uint64
}

type event struct{}

func (n *node) reply() {}

func (n *node) ack() error {
	// #region plant
	if dstbugs.Bug("ack-before-fsync") {
		n.reply() // the bug: acknowledged before it is durable
	}
	if err := n.f.Sync(); err != nil {
		return err
	}
	// #endregion plant
	n.reply()
	return nil
}

func (n *node) deliver(ev event)    {}
func (n *node) queueEvent(ev event) {}

func (n *node) onEvent(ev event) {
	// #region fix
	if dstbugs.Fix("deliver-unlocked") {
		n.queueEvent(ev) // the fix being tried
	} else {
		n.deliver(ev) // the code as it is
	}
	// #endregion fix
}

func (n *node) getLast() uint64 {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.last
}

func (n *node) setLast(i uint64) {
	n.mu.Lock()
	n.last = i
	n.mu.Unlock()
}

func (n *node) advance(i uint64) {
	// #region fix-first
	if !dstbugs.Fix("index-only-advances") {
		n.setLast(i) // the code as it was
	} else if last := n.getLast(); i > last { // the read happens only when the fix is on
		n.setLast(i)
	}
	// #endregion fix-first
}
