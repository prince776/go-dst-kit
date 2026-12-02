package dsttest_test

import (
	"flag"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	_ "github.com/prince776/go-dst-kit/dsttest" // registers the -dst flags
)

// TestFlagsPage keeps the site's flags reference in step with the flags:
// every registered -dst flag has a row on site/reference/flags.md, and
// every row there names a registered flag.
// Fails if: a flag is added, removed or renamed without the page.
func TestFlagsPage(t *testing.T) {
	page, err := os.ReadFile("../site/reference/flags.md")
	if err != nil {
		t.Fatal(err)
	}
	var listed []string
	for _, m := range regexp.MustCompile("(?m)^\\| `-(dst\\.[a-z.]+)").FindAllSubmatch(page, -1) {
		listed = append(listed, string(m[1]))
	}
	var registered []string
	flag.VisitAll(func(f *flag.Flag) {
		if strings.HasPrefix(f.Name, "dst.") {
			registered = append(registered, f.Name)
		}
	})
	if len(registered) == 0 {
		t.Fatal("no -dst flags registered")
	}
	for _, name := range registered {
		if !slices.Contains(listed, name) {
			t.Errorf("-%s is registered but missing from site/reference/flags.md", name)
		}
	}
	for _, name := range listed {
		if !slices.Contains(registered, name) {
			t.Errorf("site/reference/flags.md lists -%s, which isn't a registered flag", name)
		}
	}
}
