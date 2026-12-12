//go:build race

package dst

import (
	"runtime"
	"unsafe"

	"github.com/prince776/go-dst-kit/internal/sched"
)

// raceReadWord and raceWriteWord record, on the program's goroutine, a
// read or write of a primitive's own word where Go's runtime records one
// (a range annotation: the race filter reads the program's call below
// it, as for a buffer hand-off):
//
//   - a channel's word (sched.Chan.RaceAddr, runtime/chan.go's
//     c.raceaddr()): a send reads it (chansend's racereadpc, selectgo's
//     for each send case it polls), a close writes it (closechan's
//     racewritepc), so a close unordered with a send is a race
//     ([race-chan-close-send]);
//   - a WaitGroup's sema word (sync/waitgroup.go): the first Add from 0
//     reads it, a Wait that blocks as the first waiter writes it, so an
//     Add from 0 unordered with a Wait is a race ([race-wg-add-wait]).
//
// Only with race detection on; called outside the kit's hidden regions.
func raceReadWord(p unsafe.Pointer) {
	if p != nil && sched.RaceSim() {
		runtime.RaceReadRange(p, 1)
	}
}

func raceWriteWord(p unsafe.Pointer) {
	if p != nil && sched.RaceSim() {
		runtime.RaceWriteRange(p, 1)
	}
}
