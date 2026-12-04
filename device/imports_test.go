package device_test

import (
	"go/build"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const module = "github.com/prince776/go-dst-kit/"

// publicFace is what a device may import of go-dst-kit: the World's API,
// packages device and sim, and the fault declarations (fault, fault/faults).
var publicFace = []string{module + "dst", module + "device", module + "sim", module + "fault", module + "fault/faults"}

// outsideFace lists the imports of the package in dir (relative to the
// module's root; its non-test files, for every OS and architecture) that
// are go-dst-kit packages other than the public face.
func outsideFace(t *testing.T, dir string) []string {
	t.Helper()
	ctx := build.Default
	ctx.UseAllFiles = true // every build tag, OS and architecture
	pkg, err := ctx.ImportDir(filepath.Join("..", dir), 0)
	if err != nil {
		t.Fatalf("%s: %v", dir, err)
	}
	var bad []string
	for _, imp := range pkg.Imports {
		if strings.HasPrefix(imp, module) && !slices.Contains(publicFace, imp) {
			bad = append(bad, imp)
		}
	}
	return bad
}

// Verifies: [public-face]
// Fails if: package device or a built-in device imports a go-dst-kit
// package other than dst, device, sim, fault and fault/faults (the scheduler,
// simworld, any internal package), or (negative) the check misses
// internal/devenv's import of the scheduler.
func TestPublicFace(t *testing.T) {
	for _, dir := range []string{"device", "device/simdisk", "device/simnet"} {
		if bad := outsideFace(t, dir); len(bad) > 0 {
			t.Errorf("%s imports %v: a device may use only %v", dir, bad, publicFace)
		}
	}
	if bad := outsideFace(t, "internal/devenv"); !slices.Contains(bad, module+"internal/sched") {
		t.Errorf("the check doesn't see internal/devenv's import of internal/sched (it reports %v)", bad)
	}
}
