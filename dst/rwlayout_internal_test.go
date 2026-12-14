package dst

import (
	"sync"
	"testing"
	"unsafe"
)

// Verifies: [race-loop-locks]
// Fails if: rwLayout's size or its semaphores' offsets differ from
// sync.RWMutex's.
//
// TestRWMutexRaceLayout pins rwLayout, the mirror of sync.RWMutex whose
// semaphore addresses race detection annotates on a lock's loop path:
// a Go release that changes sync.RWMutex's fields fails here first.
// (TestRaceLoopLocks's rwmutex cases fail if an address is wrong.)
func TestRWMutexRaceLayout(t *testing.T) {
	var l rwLayout
	if a, b := unsafe.Sizeof(sync.RWMutex{}), unsafe.Sizeof(l); a != b {
		t.Fatalf("sync.RWMutex is %d bytes, its mirror rwLayout %d: update rwLayout from $GOROOT/src/sync/rwmutex.go", a, b)
	}
	if unsafe.Offsetof(l.writerSem) != unsafe.Sizeof(sync.Mutex{}) || unsafe.Offsetof(l.readerSem) != unsafe.Offsetof(l.writerSem)+4 {
		t.Fatalf("rwLayout's semaphores aren't where sync.RWMutex's are")
	}
}
