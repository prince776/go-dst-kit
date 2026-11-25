// Command mutate checks that law tests are evidence: every mutation listed
// in a mutants file must make its tests fail.
//
// A law test is evidence only if it fails when the code it protects is
// broken. The mutants file (default scripts/mutants.txt) lists mutations,
// one block each:
//
//	# [law-id] what the mutation breaks
//	file: sim/loop.go
//	old: return q[i].seq < q[j].seq
//	new: return q[i].seq > q[j].seq
//	run: ./sim TestLaw_TimeOrder
//
// A block starts at a "#" line. old must occur exactly once in file. A
// line that doesn't start with a key continues the previous old or new
// value (for multi-line code), and a literal \n or \t in new is a newline
// or tab. run is optional go test flags (for example -race, for mutants
// that introduce data races), a package pattern and a test regex. Files
// under examples/ are tested in the examples module.
//
// For each block, mutate writes the mutation, runs the tests (expecting
// them to fail), and restores the file, even on interrupt. It exits 1 if
// any mutant survives or doesn't build.
//
//	go run ./internal/tools/mutate              # every mutant
//	go run ./internal/tools/mutate simfs/       # mutants of files under simfs/
package main

import (
	"bufio"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
)

type mutant struct {
	why, file, old, new, run string
}

var keys = map[string]bool{"file": true, "old": true, "new": true, "run": true}

func parse(path string) ([]mutant, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var (
		out  []mutant
		cur  *mutant
		last string
	)
	flush := func() {
		if cur != nil && cur.file != "" {
			cur.old = strings.TrimRight(cur.old, "\n")
			cur.new = strings.NewReplacer(`\n`, "\n", `\t`, "\t").Replace(strings.TrimRight(cur.new, "\n"))
			cur.run = strings.TrimSpace(cur.run)
			out = append(out, *cur)
		}
	}
	sc := bufio.NewScanner(f)
	for n := 1; sc.Scan(); n++ {
		line := sc.Text()
		if strings.HasPrefix(line, "#") {
			flush()
			cur, last = &mutant{why: strings.TrimSpace(strings.TrimLeft(line, "# "))}, ""
			continue
		}
		if k, v, ok := strings.Cut(line, ":"); ok && keys[k] && cur != nil {
			v = strings.TrimPrefix(v, " ")
			switch k {
			case "file":
				cur.file = v
			case "old":
				cur.old = v
			case "new":
				cur.new = v
			case "run":
				cur.run = v
			}
			last = k
			continue
		}
		switch {
		case cur != nil && last == "old":
			cur.old += "\n" + line
		case cur != nil && last == "new":
			cur.new += "\n" + line
		case strings.TrimSpace(line) != "":
			return nil, fmt.Errorf("%s:%d: can't parse %q", path, n, line)
		}
	}
	flush()
	return out, sc.Err()
}

func main() {
	list := flag.String("f", "scripts/mutants.txt", "mutants file, relative to the repository root")
	flag.Parse()
	only := flag.Arg(0)

	root, err := repoRoot()
	if err != nil {
		fail(err)
	}
	mutants, err := parse(filepath.Join(root, *list))
	if err != nil {
		fail(err)
	}

	// Restore the file being mutated if we're interrupted.
	var restore func()
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt)
	go func() {
		<-sig
		if restore != nil {
			restore()
		}
		os.Exit(130)
	}()

	ran, bad := 0, 0
	for _, m := range mutants {
		if !strings.HasPrefix(m.file, only) {
			continue
		}
		ran++
		path := filepath.Join(root, m.file)
		src, err := os.ReadFile(path)
		if err != nil {
			fail(err)
		}
		if c := strings.Count(string(src), m.old); c != 1 {
			fmt.Printf("BAD    %s: old occurs %d times: %s\n", m.file, c, m.why)
			bad++
			continue
		}
		fields := strings.Fields(m.run)
		var flags []string
		for len(fields) > 0 && strings.HasPrefix(fields[0], "-") {
			flags, fields = append(flags, fields[0]), fields[1:]
		}
		if len(fields) != 2 {
			fmt.Printf("BAD    %s: run must be [flags] <package> <test regex>: %s\n", m.file, m.why)
			bad++
			continue
		}
		pkg, test := fields[0], fields[1]
		dir := root
		if strings.HasPrefix(m.file, "examples/") {
			dir = filepath.Join(root, "examples")
		}
		restore = func() { os.WriteFile(path, src, 0o644) }
		if err := os.WriteFile(path, []byte(strings.Replace(string(src), m.old, m.new, 1)), 0o644); err != nil {
			fail(err)
		}
		args := append(append([]string{"test", "-count=1"}, flags...), "-run", test, pkg)
		cmd := exec.Command("go", args...)
		cmd.Dir = dir
		outb, runErr := cmd.CombinedOutput()
		restore()
		restore = nil
		out := string(outb)
		switch {
		case runErr == nil:
			fmt.Printf("ALIVE  %s  (%s)\n", m.why, m.file)
			bad++
		case strings.Contains(out, "[build failed]") || strings.Contains(out, "[setup failed]"):
			fmt.Printf("BUILD  %s  (the mutation doesn't compile)\n", m.why)
			bad++
		default:
			fmt.Printf("KILLED %s\n", m.why)
		}
	}
	fmt.Printf("\n%d/%d mutants killed\n", ran-bad, ran)
	if bad > 0 {
		os.Exit(1)
	}
}

func repoRoot() (string, error) {
	out, err := exec.Command("go", "list", "-m", "-f", "{{.Dir}}").Output()
	if err != nil {
		return "", fmt.Errorf("finding the module root: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "mutate:", err)
	os.Exit(2)
}
