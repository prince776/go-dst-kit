package dsttest

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/prince776/go-dst-kit/internal/racereport"
)

// Verifies: [race-log-offset]
// Fails if: the worker's race log reader, after truncating what it read,
// rereads from the file's start (through the hole the race runtime's own
// offset leaves) when a read finds nothing new, instead of keeping its
// offset; or it misses a report written after the truncation, at the
// runtime's offset. (Before the fix, a skip set readTo to the truncated
// file's size: the offset after an empty skip was 0.)
func TestRaceLogOffset(t *testing.T) {
	file := filepath.Join(t.TempDir(), "race.log")
	report := raceSep + "WARNING: DATA RACE\nWrite at 0x1 by goroutine 1:\n  main.f()\n      /x/a.go:1 +0x1\n\nPrevious read at 0x1 by goroutine 2:\n  main.g()\n      /x/a.go:2 +0x1\n\nGoroutine 1 (running) created at:\n  main.main()\n      /x/a.go:3 +0x1\n" + raceSep
	f, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE, 0o644) // the race runtime's: no O_APPEND
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	write := func() {
		if _, err := f.Write([]byte(report)); err != nil {
			t.Fatal(err)
		}
	}
	l := &raceLog{file: file}
	count := func() int {
		n := 0
		if err := l.read(func(racereport.Report) { n++ }); err != nil {
			t.Fatal(err)
		}
		return n
	}
	write()
	if n := count(); n != 1 {
		t.Fatalf("first read: %d reports, want 1", n)
	}
	at := l.readTo
	l.skip() // nothing new: the file was truncated to 0 by the read
	if l.readTo != at {
		t.Errorf("after a read finding nothing, the offset is %d, want %d (the runtime's): the next read would scan the hole from 0", l.readTo, at)
	}
	write() // at the runtime's offset, past a hole
	if n := count(); n != 1 {
		t.Errorf("after the truncation: %d reports, want 1", n)
	}
	if fi, err := os.Stat(file); err != nil || fi.Size() != 0 {
		t.Errorf("the log after reading everything: %v bytes, %v; want truncated", fi.Size(), err)
	}
}
