//go:build dstbugs

package raft

import (
	"runtime"
	"testing"
)

// TestZZCount: the phase-3 sweep, then the process's goroutines and stack memory (measurement only).
func TestZZCount(t *testing.T) {
	t.Run("sweep", TestDSTPhase3Sweep)
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	t.Logf("ZZCOUNT goroutines=%d stack_inuse_MB=%.1f heap_inuse_MB=%.1f", runtime.NumGoroutine(), float64(m.StackInuse)/1e6, float64(m.HeapInuse)/1e6)
}
