// Command genvariants regenerates the tracking layer's wrapper variants
// (dst/trackvar.go, dst/trackvar_test.go) from the tables in the
// genvariants package. go generate ./dst runs it from the dst
// directory, where it writes both files next to it.
//
//	go run ./internal/genvariants/cmd   (from dst/)
package main

import (
	"fmt"
	"maps"
	"os"
	"slices"

	"github.com/prince776/go-dst-kit/dst/internal/genvariants"
)

func main() {
	files := genvariants.Files()
	for _, name := range slices.Sorted(maps.Keys(files)) {
		if err := os.WriteFile(name, files[name], 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "genvariants: %s: %v\n", name, err)
			os.Exit(1)
		}
	}
}
