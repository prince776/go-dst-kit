// Command testfast is the edit-test loop's tier. It tests, without -race
// and with -short, the packages a change touches: those with a changed
// file and every package of the same module that depends on one (its
// tests included).
//
//	testfast              changes since the merge base with origin/main, and uncommitted ones
//	testfast --base REF   since REF instead
//	testfast --race       the same packages under -race (before pushing)
//	testfast --full       without -short: the slow tests' full forms
//	testfast --list       print the packages, run nothing
//	testfast -- ARGS      pass ARGS to go test (-short, -run X, ...)
//
// A change to a module's go.mod or to a file outside any package tests the
// whole module. A change to dst/ also tests dstlint's substitution table
// (it checks dst's exported API, loaded at run time), and the dstlint
// module runs on Go 1.26, which it needs, whatever GOTOOLCHAIN pins. See
// CONTRIBUTING.md for the tiers.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

// modules are the repository's modules but the root, by directory: a
// path under one belongs to it, the rest to the root.
var modules = []string{"integration/dstgrpc", "integration/x", "dstlint", "examples", "site/snippets", "tools"}

// apiWatchers: dstlint's substitution table is checked against dst's
// exported API, which its test loads from the root at run time (no
// import shows it), so a change to dst/ tests it too.
var apiWatchers = map[string][2]string{"dst/": {"dstlint", "github.com/prince776/go-dst-kit/dstlint/internal/subst"}}

// toolchain: dstlint's module needs Go 1.26 (its go.mod says so): run it
// with that toolchain whatever GOTOOLCHAIN pins for the rest.
var toolchain = map[string]string{"dstlint": "go1.26.0"}

func main() { os.Exit(run(os.Args[1:], os.Stdout)) }

func run(args []string, stdout io.Writer) int {
	var goargs []string
	if i := slices.Index(args, "--"); i >= 0 {
		args, goargs = args[:i], args[i+1:]
	}
	base := "origin/main"
	if i := slices.Index(args, "--base"); i >= 0 && i+1 < len(args) {
		base = args[i+1]
	}
	root, err := git("", "rev-parse", "--show-toplevel")
	if err != nil {
		fmt.Fprintln(os.Stderr, "testfast:", err)
		return 2
	}
	root = strings.TrimSpace(root)
	files, err := changedFiles(root, base)
	if err != nil {
		fmt.Fprintln(os.Stderr, "testfast:", err)
		return 2
	}
	byMod := map[string][]string{}
	for _, f := range files {
		m := moduleOf(f)
		byMod[m] = append(byMod[m], f)
	}
	if len(byMod) == 0 {
		fmt.Fprintln(stdout, "no changes since", base)
		return 0
	}
	extra := map[string]map[string]bool{}
	for _, f := range byMod["."] {
		for prefix, w := range apiWatchers {
			if strings.HasPrefix(f, prefix) && strings.HasSuffix(f, ".go") {
				if extra[w[0]] == nil {
					extra[w[0]] = map[string]bool{}
				}
				extra[w[0]][w[1]] = true
				if _, ok := byMod[w[0]]; !ok {
					byMod[w[0]] = nil
				}
			}
		}
	}
	code := 0
	mods := make([]string, 0, len(byMod))
	for m := range byMod {
		mods = append(mods, m)
	}
	slices.Sort(mods)
	for _, mod := range mods {
		fs := byMod[mod]
		if mod == "site/snippets" {
			continue // compiled by the docs job, not tested
		}
		set := map[string]bool{}
		if slices.ContainsFunc(fs, func(f string) bool {
			return strings.HasSuffix(f, ".go") || strings.HasSuffix(f, "go.mod") || strings.HasSuffix(f, "go.sum") || strings.Contains(f, "/testdata/")
		}) {
			pkgs, err := affected(root, mod, fs)
			if err != nil {
				fmt.Fprintln(os.Stderr, "testfast:", err)
				return 2
			}
			for _, p := range pkgs {
				set[p] = true
			}
		}
		for p := range extra[mod] {
			set[p] = true
		}
		if len(set) == 0 {
			continue
		}
		pkgs := make([]string, 0, len(set))
		for p := range set {
			pkgs = append(pkgs, p)
		}
		slices.Sort(pkgs)
		if slices.Contains(args, "--list") {
			fmt.Fprintf(stdout, "[%s]\n  %s\n", mod, strings.Join(pkgs, "\n  "))
			continue
		}
		var flags []string
		if slices.Contains(args, "--race") {
			flags = append(flags, "-race")
		}
		if !slices.Contains(args, "--full") {
			flags = append(flags, "-short")
		}
		fmt.Fprintf(stdout, "[%s] go test %s %d package(s)\n", mod, strings.Join(flags, " "), len(pkgs))
		cmd := exec.Command("go", append(append(append([]string{"test", "-count=1"}, flags...), goargs...), pkgs...)...)
		cmd.Dir = filepath.Join(root, mod)
		cmd.Env = modenv(mod)
		cmd.Stdout, cmd.Stderr = stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			code = 1
		}
	}
	return code
}

func git(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			return "", fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(string(ee.Stderr)))
		}
		return "", err
	}
	return string(out), nil
}

// changedFiles is what changed since the merge base with base: committed,
// in the worktree, and untracked.
func changedFiles(root, base string) ([]string, error) {
	mb, err := git(root, "merge-base", base, "HEAD")
	if err != nil {
		return nil, err
	}
	diff, err := git(root, "diff", "--name-only", strings.TrimSpace(mb))
	if err != nil {
		return nil, err
	}
	untracked, err := git(root, "ls-files", "--others", "--exclude-standard")
	if err != nil {
		return nil, err
	}
	set := map[string]bool{}
	for _, f := range append(strings.Fields(diff), strings.Fields(untracked)...) {
		if !strings.HasPrefix(f, "ad/") && !strings.HasPrefix(f, "site/node_modules/") {
			set[f] = true
		}
	}
	out := make([]string, 0, len(set))
	for f := range set {
		out = append(out, f)
	}
	slices.Sort(out)
	return out, nil
}

func moduleOf(path string) string {
	for _, m := range modules {
		if path == m || strings.HasPrefix(path, m+"/") {
			return m
		}
	}
	return "."
}

func modenv(mod string) []string {
	env := os.Environ()
	if tc, ok := toolchain[mod]; ok {
		env = append(env, "GOTOOLCHAIN="+tc)
	}
	return env
}

type pkg struct {
	ImportPath   string
	Dir          string
	Deps         []string
	TestImports  []string
	XTestImports []string
}

// packages is each package of mod: its import path, directory, and what
// it and its tests depend on.
func packages(root, mod string) ([]pkg, error) {
	cmd := exec.Command("go", "list", "-e", "-json=ImportPath,Dir,Deps,TestImports,XTestImports", "./...")
	cmd.Dir = filepath.Join(root, mod)
	cmd.Env = modenv(mod)
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go list in %s: %v", mod, err)
	}
	var pkgs []pkg
	dec := json.NewDecoder(strings.NewReader(string(out)))
	for {
		var p pkg
		if err := dec.Decode(&p); err == io.EOF {
			break
		} else if err != nil {
			return nil, err
		}
		pkgs = append(pkgs, p)
	}
	return pkgs, nil
}

// affected is the packages of mod that files change: the packages holding
// them, and every package whose code or tests depend on one. A go.mod,
// go.sum, or a Go file outside any package is the whole module.
func affected(root, mod string, files []string) ([]string, error) {
	pkgs, err := packages(root, mod)
	if err != nil {
		return nil, err
	}
	return pick(root, pkgs, files), nil
}

// pick is the packages files change, of a module's pkgs.
func pick(root string, pkgs []pkg, files []string) []string {
	byDir := map[string]string{}
	deps := map[string]map[string]bool{}
	for _, p := range pkgs {
		byDir[p.Dir] = p.ImportPath
		deps[p.ImportPath] = setOf(p.Deps)
	}
	whole := false
	changed := map[string]bool{}
	for _, f := range files {
		d := filepath.Dir(filepath.Join(root, f))
		switch {
		case strings.HasSuffix(f, "go.mod") || strings.HasSuffix(f, "go.sum"):
			whole = true
		case byDir[d] != "":
			changed[byDir[d]] = true
		case strings.HasSuffix(f, ".go") || strings.Contains(f, "/testdata/"):
			// testdata, or a file in a directory with no package: the
			// package above it owns it.
			for strings.HasPrefix(d, root) && byDir[d] == "" {
				d = filepath.Dir(d)
			}
			if ip := byDir[d]; ip != "" {
				changed[ip] = true
			} else {
				whole = true
			}
		}
	}
	var out []string
	for _, p := range pkgs {
		if whole {
			out = append(out, p.ImportPath)
			continue
		}
		reach := setOf(p.Deps)
		reach[p.ImportPath] = true
		for _, t := range append(slices.Clone(p.TestImports), p.XTestImports...) {
			reach[t] = true
			for d := range deps[t] {
				reach[d] = true
			}
		}
		for c := range changed {
			if reach[c] {
				out = append(out, p.ImportPath)
				break
			}
		}
	}
	return out
}

func setOf(xs []string) map[string]bool {
	m := make(map[string]bool, len(xs))
	for _, x := range xs {
		m[x] = true
	}
	return m
}
