package kv_test

import (
	"strings"

	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/examples/tutorial/ch2"
)

// watchTwice is a watch: a value the debugger follows through a run.
// dst explain DIR 'watch "writes applied twice"' shows the cluster just
// after the first write the store applied a second time (the bug that
// KV_PLANT=NewIDPerAttempt plants), the step it happened in, not the
// end-of-run check that finds it. A request id is the client's name, the
// write's number and, in that bug, the attempt's.
//
// store is a function because the host that makes the store starts after
// setup. It reads the store between steps, without the World, and a sweep never
// calls it: only a run that records its events does.
func watchTwice(h *dsttest.Harness, store func() *kv.Store) {
	h.Watch("writes applied twice", func() any {
		writes, twice := map[string]bool{}, 0
		for _, id := range store().AppliedIDs() {
			write := strings.Join(strings.SplitN(id, "-", 3)[:2], "-")
			if writes[write] {
				twice++
			}
			writes[write] = true
		}
		return twice
	})
}
