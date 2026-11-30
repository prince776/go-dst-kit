package faults_test

import (
	"go/build"
	"strings"
	"testing"
)

// Verifies: [no-special-access] (the imports)
// Fails if: package faults imports a go-dst-kit package other than fault
// and device (the runner, the scheduler, an internal package): a test's
// own faults couldn't do what the built-ins do. The runner's half, a
// copy of a built-in running exactly as it, is dsttest's
// TestBuiltinCopyRunsTheSame.
func TestImportsOnlyThePublicAPI(t *testing.T) {
	ctx := build.Default
	ctx.UseAllFiles = true
	pkg, err := ctx.ImportDir(".", 0)
	if err != nil {
		t.Fatal(err)
	}
	const module = "github.com/prince776/go-dst-kit/"
	for _, imp := range pkg.Imports {
		if strings.HasPrefix(imp, module) && imp != module+"fault" && imp != module+"device" {
			t.Errorf("package faults imports %s", imp)
		}
	}
	if len(pkg.Imports) == 0 {
		t.Fatal("no imports read (vacuous)")
	}
}
