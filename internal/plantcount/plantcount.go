// Package plantcount counts how often code reaches each planted-bug
// switch (package dstbugs), process-wide: a runner reads the counts of the
// process its runs ran in (a worker's, reported after each run).
package plantcount

import (
	"sync"
	"sync/atomic"
)

var counts sync.Map // name -> *atomic.Int64

// Add counts a reach of the switch name.
func Add(name string) {
	c, ok := counts.Load(name)
	if !ok {
		c, _ = counts.LoadOrStore(name, new(atomic.Int64))
	}
	c.(*atomic.Int64).Add(1)
}

// Get is name's count.
func Get(name string) int64 {
	if c, ok := counts.Load(name); ok {
		return c.(*atomic.Int64).Load()
	}
	return 0
}

// All is every switch's count (nil when none was reached).
func All() map[string]int64 {
	var out map[string]int64
	counts.Range(func(k, v any) bool {
		if out == nil {
			out = map[string]int64{}
		}
		out[k.(string)] = v.(*atomic.Int64).Load()
		return true
	})
	return out
}
