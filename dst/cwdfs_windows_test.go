package dst

import (
	"path/filepath"
	"testing"
)

// CI doesn't run Windows: this is vetted there, and runs for whoever
// tests on it. Fails if: a name built with filepath reaches a disk with
// backslashes.
func TestNamesReachDisksWithSlashes(t *testing.T) {
	if got := newCwdFS(nil, "").join(filepath.Join("wal", "seg", "1")); got != "wal/seg/1" {
		t.Errorf("join = %q", got)
	}
}
