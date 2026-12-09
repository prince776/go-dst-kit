package fault_test

import (
	"go/build"
	"strings"
	"testing"
)

// Verifies: [std-only]
// Fails if: package fault imports anything outside the standard library
// (for any OS or architecture) other than internal/mixhook (the runner's
// resolution hook, itself std-only), or, the negative case, the check
// doesn't see this test's own import of fault.
func TestStdOnly(t *testing.T) {
	ctx := build.Default
	ctx.UseAllFiles = true
	pkg, err := ctx.ImportDir(".", 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, imp := range pkg.Imports {
		if imp == "github.com/prince776/go-dst-kit/internal/mixhook" {
			continue // the resolution hook; imports nothing itself
		}
		if strings.Contains(strings.SplitN(imp, "/", 2)[0], ".") {
			t.Errorf("package fault imports %s", imp)
		}
	}
	if !strings.Contains(strings.Join(pkg.XTestImports, " "), "go-dst-kit/fault") {
		t.Errorf("the check can't see test imports: %v", pkg.XTestImports)
	}
}
