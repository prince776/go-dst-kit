package device_test

import (
	"go/build"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const module = "github.com/prince776/go-dst-kit/"

// publicFace is what a device may import of go-dst-kit: the World's API,
// packages device and sim, and the fault declarations (fault, faults).
var publicFace = []string{module + "dst", module + "device", module + "sim", module + "fault", module + "faults"}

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
		if (dir == "device/simdisk" || dir == "device/simnet") && imp == module+"internal/devicehook" && onlySetsDeviceHooks(t, dir) {
			continue
		}
		if strings.HasPrefix(imp, module) && !slices.Contains(publicFace, imp) {
			bad = append(bad, imp)
		}
	}
	return bad
}

// onlySetsDeviceHooks reports whether the package in dir uses
// internal/devicehook only to set its vars, each once: simdisk NewMux
// and ReleaseDisk, simnet ReleaseNet.
func onlySetsDeviceHooks(t *testing.T, dir string) bool {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join("..", dir, "*.go"))
	uses, sets := 0, 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		s := string(b)
		uses += strings.Count(s, "devicehook.")
		sets += strings.Count(s, "devicehook.NewMux = ") + strings.Count(s, "devicehook.ReleaseDisk = ") + strings.Count(s, "devicehook.ReleaseNet = ")
	}
	want := map[string]int{"device/simdisk": 2, "device/simnet": 1}[dir]
	return uses == want && sets == want
}

// Verifies: [public-face]
// Fails if: package device or a built-in device imports a go-dst-kit
// package other than dst, device, fault and faults (the scheduler, simworld, any
// internal package; internal/devicehook passes only while simdisk does nothing
// with it but set NewMux and ReleaseDisk, and simnet ReleaseNet, once each),
// or (negative) the check misses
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
