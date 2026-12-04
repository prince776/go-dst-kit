// Package repo finds the go-dst-kit repository the tools work on.
package repo

import (
	"bufio"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// Module is the kit's module path.
const Module = "github.com/prince776/go-dst-kit"

// Root is the repository's root: the nearest directory, from the working
// directory up, whose go.mod declares the kit's module. The tools run
// from anywhere inside the repository, as the Python scripts did.
func Root() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if isKit(filepath.Join(dir, "go.mod")) {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("not inside the go-dst-kit repository (no go.mod declaring " + Module + " above the working directory)")
		}
		dir = parent
	}
}

func isKit(gomod string) bool {
	f, err := os.Open(gomod)
	if err != nil {
		return false
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	for s.Scan() {
		if line := strings.TrimSpace(s.Text()); strings.HasPrefix(line, "module ") {
			return strings.TrimSpace(strings.TrimPrefix(line, "module ")) == Module
		}
	}
	return false
}
