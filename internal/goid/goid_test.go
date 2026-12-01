package goid

import (
	"bytes"
	"runtime"
	"sync"
	"testing"
)

// Verifies: [goid-identifies]
// Fails if: Cheap changes between calls on one goroutine (also across a
// stack growth, which moves the stack but not the g), or two goroutines
// alive at the same time get the same value. A constant would pass the
// first half and fail the second; a counter would fail the first. Run
// with -tags purego for the portable path.
func TestGoidIdentifies(t *testing.T) {
	const n = 256
	ids := make([]uint64, n)
	var started, release sync.WaitGroup
	started.Add(n)
	release.Add(1)
	var bad sync.Map
	for i := range n {
		go func() {
			first := Cheap()
			grow(200) // move this goroutine's stack
			if Cheap() != first {
				bad.Store(i, "changed after the stack grew")
			}
			ids[i] = first
			started.Done()
			release.Wait() // stay alive until every goroutine has its value
			if Cheap() != first {
				bad.Store(i, "changed while alive")
			}
		}()
	}
	started.Wait()
	seen := map[uint64]int{}
	for i, id := range ids {
		if j, dup := seen[id]; dup {
			t.Errorf("goroutines %d and %d, both alive, have the same Cheap %#x", j, i, id)
		}
		seen[id] = i
	}
	release.Done()
	bad.Range(func(k, v any) bool { t.Errorf("goroutine %v: %v", k, v); return true })
}

// Verifies: [id-is-the-runtimes]
// Fails if: ID isn't the number in the goroutine's own runtime.Stack
// header, two live goroutines share an ID, or a header in another format
// (the runtime changed it) reads as a number instead of 0.
func TestIDIsTheRuntimes(t *testing.T) {
	const n = 64
	type pair struct{ id, header uint64 }
	got := make([]pair, n)
	var wg, release sync.WaitGroup
	wg.Add(n)
	release.Add(1)
	for i := range n {
		go func() {
			var buf [256]byte
			b := buf[:runtime.Stack(buf[:], false)]
			line, _, _ := bytes.Cut(b, []byte("\n"))
			var h uint64
			for _, f := range bytes.Fields(line)[1:2] {
				for _, c := range f {
					h = h*10 + uint64(c-'0')
				}
			}
			got[i] = pair{ID(), h}
			wg.Done()
			release.Wait()
		}()
	}
	wg.Wait()
	seen := map[uint64]bool{}
	for i, p := range got {
		if p.id == 0 || p.id != p.header {
			t.Errorf("goroutine %d: ID %d, its header says %d", i, p.id, p.header)
		}
		if seen[p.id] {
			t.Errorf("goroutine %d: ID %d taken by another live goroutine", i, p.id)
		}
		seen[p.id] = true
	}
	release.Done()
	for _, c := range []struct {
		in   string
		want uint64
	}{
		{"goroutine 42 [running]:\nmain.main()", 42},
		{"goroutine 7 [chan receive]:", 7},
		{"goroutine 42 running:", 0},               // no "[": another format
		{"goroutine id=42 [running]:", 0},          // not a number
		{"g 42 [running]:", 0},                     // another word
		{"goroutine 42", 0},                        // cut short
		{"goroutine  [running]:", 0},               // no number
		{"goroutine 18446744073709551616 [x]:", 0}, // overflows
	} {
		if got := parse([]byte(c.in)); got != c.want {
			t.Errorf("parse(%q) = %d, want %d", c.in, got, c.want)
		}
	}
}

// grow uses enough stack to make the runtime copy it.
func grow(depth int) byte {
	var pad [512]byte
	pad[depth%512] = byte(depth)
	if depth == 0 {
		return pad[0]
	}
	return grow(depth-1) + pad[depth%512]
}

func BenchmarkCheap(b *testing.B) {
	for b.Loop() {
		Cheap()
	}
}

func BenchmarkID(b *testing.B) {
	for b.Loop() {
		ID()
	}
}

// BenchmarkIDParallel shows the print lock: parallel callers queue.
func BenchmarkIDParallel(b *testing.B) {
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			ID()
		}
	})
}
