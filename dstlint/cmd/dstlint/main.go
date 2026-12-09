// Command dstlint reports code in simulated packages that escapes the
// dst World. Usage: dstlint ./...
//
// A package is simulated code when one of its non-test files imports dst
// or a file of it says //dst:simulated, and none says //dst:real. When
// none of the packages it was given is, dstlint says so on standard
// error: it checked nothing.
package main

import (
	"fmt"
	"os"
	"regexp"
	"strings"

	"golang.org/x/tools/go/analysis/singlechecker"
	"golang.org/x/tools/go/packages"

	"github.com/prince776/go-dst-kit/dstlint"
	"github.com/prince776/go-dst-kit/dstlint/internal/loadfail"
	"github.com/prince776/go-dst-kit/dstlint/internal/scope"
)

func main() {
	if pats, tags, tests := args(os.Args[1:]); len(pats) > 0 {
		n, pkgs, err := inScope(pats, tags, tests)
		// A load that found nothing, or failed only because the tool's Go
		// is older than the module's, must not read as a quiet pass
		// ([loads-or-says-why]); the checker below fails the run too.
		if why := loadfail.Check(err, pkgs, pats); why != "" {
			fmt.Fprintln(os.Stderr, "dstlint: "+why)
		} else if n == 0 {
			fmt.Fprintf(os.Stderr, "dstlint: none of these packages is simulated code, so nothing was checked: "+
				"a package is when one of its non-test files imports %s, or a file of it has a //dst:simulated comment\n", dstPath)
		}
	}
	singlechecker.Main(dstlint.Analyzer)
}

const dstPath = "github.com/prince776/go-dst-kit/dst"

// valueFlags are the flags that take a value as the next argument.
var valueFlags = map[string]bool{"c": true, "disable": true, "only": true, "tags": true, "cpuprofile": true, "memprofile": true, "trace": true, "debug": true}

// args finds the package patterns, -tags and -test in the command line
// the checker will parse.
func args(a []string) (pats []string, tags string, tests bool) {
	tests = true
	for i := 0; i < len(a); i++ {
		s := a[i]
		if s == "--" {
			return append(pats, a[i+1:]...), tags, tests
		}
		if !strings.HasPrefix(s, "-") {
			return append(pats, a[i:]...), tags, tests
		}
		name, val, hasVal := strings.Cut(strings.TrimLeft(s, "-"), "=")
		if valueFlags[name] && !hasVal && i+1 < len(a) {
			i++
			val = a[i]
		}
		switch name {
		case "tags":
			tags = val
		case "test":
			tests = !hasVal || val == "true" || val == "1"
		}
	}
	return pats, tags, tests
}

var marker = regexp.MustCompile(`(?m)^\s*//dst:(simulated|real)\s*$`)

// inScope counts the packages that are simulated code (internal/scope).
// Its packages go to loadfail.Check, which says when a load silently
// found nothing ([loads-or-says-why]).
func inScope(pats []string, tags string, tests bool) (int, []*packages.Package, error) {
	cfg := &packages.Config{Mode: packages.NeedName | packages.NeedFiles | packages.NeedImports, Tests: tests}
	if tags != "" {
		cfg.BuildFlags = []string{"-tags=" + tags}
	}
	pkgs, err := packages.Load(cfg, pats...)
	if err != nil {
		return 0, nil, err
	}
	n := 0
	for _, p := range pkgs {
		var real, marked, imports bool
		for _, f := range p.GoFiles {
			src, err := os.ReadFile(f)
			if err != nil {
				return 0, nil, err
			}
			for _, m := range marker.FindAllSubmatch(src, -1) {
				real = real || string(m[1]) == "real"
				marked = marked || string(m[1]) == "simulated"
			}
			if !strings.HasSuffix(f, "_test.go") && strings.Contains(string(src), `"`+dstPath+`"`) {
				imports = true
			}
		}
		if scope.InScope(real, marked, imports) {
			n++
		}
	}
	return n, pkgs, nil
}
