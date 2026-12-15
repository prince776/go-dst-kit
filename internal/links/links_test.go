package links

import (
	"encoding/binary"
	"runtime"
	"testing"
)

// Verifies: [links-bounded]
// Fails if a million unique datagrams (sequence-numbered payloads), each
// sent and received on a packet connection, leave more than SendCap sends
// in the index (its order or its hash map), or the log's live heap grows
// by more than 16 MiB over them (the review measured 1,000,000 map entries
// and ~181 MB when aged sends stayed in the map).
func TestLinksBounded(t *testing.T) {
	prev := SendCap
	SendCap = 10_000
	defer func() { SendCap = prev }()
	var step uint64
	var now int64
	l := New(func() uint64 { return step }, func() int64 { return now })
	tx, rx := l.NewPacket("a:1"), l.NewPacket("b:1")
	heap := func() uint64 {
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return m.HeapAlloc
	}
	before := heap()
	p := make([]byte, 16)
	const n = 1_000_000
	for i := range n {
		step++
		now += 1000
		binary.LittleEndian.PutUint64(p, uint64(i))
		tx.WriteTo("a/sender#1", l.Begin(), p, "b:1", len(p), nil)
		// Received unwoken: the index alone is measured, no link row.
		rx.ReadFrom("b/reader#2", l.Begin(), p, len(p), "a:1", nil, Wake{})
	}
	after := heap()
	if len(l.order) > SendCap+1 || len(l.sends) > SendCap+1 {
		t.Errorf("after %d unique datagrams: %d sends in order, %d hashes in the index; want at most %d", n, len(l.order), len(l.sends), SendCap+1)
	}
	if after > before && after-before > 16<<20 {
		t.Errorf("the log's heap grew by %d MiB over %d datagrams", (after-before)>>20, n)
	}
	runtime.KeepAlive(l)
}
