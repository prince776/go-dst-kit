// Package goid identifies goroutines: the kit's one dependency on the Go
// runtime's internals. Everything that tells goroutines apart (the
// scheduler's identity checks, the task registry, the escape detectors)
// goes through it, so a Go release that changes either way of reading a
// goroutine's identity breaks one package, and its tests say so in CI.
//
// Two ways:
//
//   - Cheap: the address of the runtime's g for the goroutine, read with
//     two instructions of assembly on amd64 and arm64 (Fast). A g is a heap
//     object the collector never moves, reused only after its goroutine
//     exits, so two live goroutines never share one and a goroutine's
//     never changes. Elsewhere (and with the purego build tag) Cheap is ID.
//   - ID: the goroutine's numeric ID, parsed from runtime.Stack's first
//     line ("goroutine 42 [running]:"): about 2µs, under the runtime's
//     process-wide print lock, so parallel callers queue on it.
//
// Verified:
//   - [goid-identifies] Cheap is the same for every call on one goroutine
//     (across a stack growth too) and differs between goroutines alive at
//     the same time, on both paths.
//   - [id-is-the-runtimes] ID is the number in the goroutine's
//     runtime.Stack header, distinct for live goroutines; a header in
//     another format reads as 0, never as a wrong number.
package goid

import (
	"bytes"
	"runtime"
	"strconv"
)

// Cheap identifies the calling goroutine among the live ones (see the
// package doc). It is not the goroutine's ID unless Fast is false.
func Cheap() uint64 { return getg() }

// ID is the calling goroutine's numeric ID, from runtime.Stack.
func ID() uint64 {
	var buf [64]byte
	return parse(buf[:runtime.Stack(buf[:], false)])
}

// parse reads the ID from a stack trace's header, "goroutine N [": 0 if
// it isn't in that form.
func parse(b []byte) uint64 {
	b, ok := bytes.CutPrefix(b, []byte("goroutine "))
	if !ok {
		return 0
	}
	i := bytes.IndexByte(b, ' ')
	if i <= 0 || len(b) < i+2 || b[i+1] != '[' {
		return 0
	}
	id, err := strconv.ParseUint(string(b[:i]), 10, 64)
	if err != nil {
		return 0
	}
	return id
}
