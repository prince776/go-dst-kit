// Command checklaws keeps the laws' bookkeeping.
//
// A law is a bullet "//   - [id] ..." under a "// Verified:" line of a doc
// comment. A test names the laws it proves in a "// Verifies: [id], [id]"
// line of the comment above it (ids may run on to the next lines, up to
// "// Fails if"). It fails if:
//
//   - a law has no test naming it;
//
//   - a test names a law no Verified list declares;
//
//   - a law id is declared in two places (one guarantee has one home; two
//     guarantees have two names), but for tools/laws-allow.txt's
//     "duplicate ID" lines;
//
//   - a Test or Fuzz function has no Verifies line, but for the tests
//     tools/laws-allow.txt lists: a directory ("examples/": every test
//     under it) or one test ("dsttest/path_test.go TestFork"). A new test
//     states the law it proves, or is added there with the reason;
//
//   - tools/laws-allow.txt lists a test that now has a Verifies line, or
//     is gone (the list only shrinks by itself being kept true).
//
//     checklaws           check
//     checklaws --list    also print every law with the tests naming it
//
// Run it from anywhere in the repository.
package main

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/prince776/go-dst-kit/tools/internal/repo"
)

func main() {
	root, err := repo.Root()
	if err != nil {
		fmt.Fprintln(os.Stderr, "checklaws:", err)
		os.Exit(2)
	}
	os.Exit(run(root, slices.Contains(os.Args[1:], "--list"), os.Stdout, os.Stderr))
}

const id = `\[([a-z0-9][a-z0-9._-]*)\]`

var (
	reVerified = regexp.MustCompile(`^//\s*Verified:\s*$`)
	reLaw      = regexp.MustCompile(`^//\s+-\s+` + id)
	reTest     = regexp.MustCompile(`^func ((?:Test|Fuzz)\w*)\(`)
	reFailsIf  = regexp.MustCompile(`^//\s*Fails if`)
	reID       = regexp.MustCompile(id)
	skip       = map[string]bool{".git": true, "node_modules": true, "testdata": true, ".vitepress": true}
)

type test struct{ file, name string }

// books is what the source says: laws by id with where each is declared,
// the tests naming each, every test, and those naming none.
type books struct {
	laws     map[string][]string
	verifies map[string][]string
	tests    map[test]bool
	unmarked []test
}

func read(root string) (*books, error) {
	b := &books{laws: map[string][]string{}, verifies: map[string][]string{}, tests: map[test]bool{}}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != root && skip[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		lines := strings.Split(strings.ToValidUTF8(string(src), "�"), "\n")
		inVerified := false
		for n, line := range lines {
			s := strings.TrimSpace(line)
			if reVerified.MatchString(s) {
				inVerified = true
				continue
			}
			if inVerified {
				if !strings.HasPrefix(s, "//") {
					inVerified = false
				} else if m := reLaw.FindStringSubmatch(s); m != nil {
					b.laws[m[1]] = append(b.laws[m[1]], fmt.Sprintf("%s:%d", rel, n+1))
				}
			}
		}
		if !strings.HasSuffix(path, "_test.go") {
			return nil
		}
		for n, line := range lines {
			m := reTest.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			t := test{rel, m[1]}
			b.tests[t] = true
			top := n
			for top > 0 && strings.HasPrefix(lines[top-1], "//") {
				top--
			}
			found := false
			for i := top; i < n; i++ {
				before, part, ok := strings.Cut(lines[i], "Verifies:")
				_ = before
				if !ok {
					continue
				}
				found = true
				for j := i + 1; j < n && !reFailsIf.MatchString(lines[j]) && strings.TrimSpace(lines[j]) != "//" && j-i <= 3; j++ {
					part += " " + lines[j]
				}
				for _, law := range reID.FindAllStringSubmatch(part, -1) {
					b.verifies[law[1]] = append(b.verifies[law[1]], fmt.Sprintf("%s:%d %s", rel, n+1, t.name))
				}
			}
			if !found {
				b.unmarked = append(b.unmarked, t)
			}
		}
		return nil
	})
	return b, err
}

func run(root string, list bool, stdout, stderr io.Writer) int {
	b, err := read(root)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	var allowDirs []string
	allowTests, allowDups := map[test]bool{}, map[string]bool{}
	allow, err := os.ReadFile(filepath.Join(root, "tools", "laws-allow.txt"))
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	for _, line := range strings.Split(string(allow), "\n") {
		line, _, _ = strings.Cut(line, "#")
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		f := strings.Fields(line)
		switch {
		case f[0] == "duplicate":
			allowDups[f[1]] = true
		case len(f) == 1 && strings.HasSuffix(f[0], "/"):
			allowDirs = append(allowDirs, f[0])
		case len(f) == 2:
			allowTests[test{f[0], f[1]}] = true
		default:
			fmt.Fprintf(stderr, "tools/laws-allow.txt: can't read '%s'\n", line)
			return 1
		}
	}

	var bad []string
	for _, law := range sorted(b.laws) {
		if _, ok := b.verifies[law]; !ok {
			bad = append(bad, fmt.Sprintf("%s: law [%s] has no test naming it (// Verifies: [%s])", b.laws[law][0], law, law))
		}
		if len(b.laws[law]) > 1 && !allowDups[law] {
			bad = append(bad, fmt.Sprintf("%s: law [%s] is declared more than once: %s", b.laws[law][0], law, strings.Join(b.laws[law], ", ")))
		}
	}
	for _, law := range sorted(b.verifies) {
		if _, ok := b.laws[law]; !ok {
			bad = append(bad, fmt.Sprintf("%s: names [%s], which no Verified list declares", b.verifies[law][0], law))
		}
	}
	inDir := func(f string) bool {
		return slices.ContainsFunc(allowDirs, func(d string) bool { return strings.HasPrefix(f, d) })
	}
	unmarked := map[test]bool{}
	for _, t := range b.unmarked {
		unmarked[t] = true
		if !inDir(t.file) && !allowTests[t] {
			bad = append(bad, fmt.Sprintf("%s: %s has no // Verifies: line (state its law, or list it in tools/laws-allow.txt with the reason)", t.file, t.name))
		}
	}
	listed := make([]test, 0, len(allowTests))
	for t := range allowTests {
		listed = append(listed, t)
	}
	slices.SortFunc(listed, func(a, b test) int {
		if c := strings.Compare(a.file, b.file); c != 0 {
			return c
		}
		return strings.Compare(a.name, b.name)
	})
	for _, t := range listed {
		if !b.tests[t] {
			bad = append(bad, fmt.Sprintf("tools/laws-allow.txt: %s %s doesn't exist any more: remove the line", t.file, t.name))
		} else if !unmarked[t] {
			bad = append(bad, fmt.Sprintf("tools/laws-allow.txt: %s %s has a Verifies line now: remove the line", t.file, t.name))
		}
	}
	for _, law := range sorted(allowDups) {
		if len(b.laws[law]) < 2 {
			bad = append(bad, fmt.Sprintf("tools/laws-allow.txt: [%s] isn't declared twice any more: remove the line", law))
		}
	}

	if list {
		for _, law := range sorted(b.laws) {
			fmt.Fprintf(stdout, "[%s] %s\n", law, b.laws[law][0])
			for _, v := range b.verifies[law] {
				fmt.Fprintf(stdout, "    %s\n", v)
			}
		}
	}
	if len(bad) > 0 {
		fmt.Fprintln(stdout, strings.Join(bad, "\n"))
		return 1
	}
	n := 0
	for _, t := range b.unmarked {
		if allowTests[t] {
			n++
		}
	}
	fmt.Fprintf(stdout, "laws: %d declared, each with a test; %d tests, %d naming a law, %d listed in laws-allow.txt, %d under its directories\n",
		len(b.laws), len(b.tests), len(b.tests)-len(b.unmarked), n, len(b.unmarked)-n)
	return 0
}

func sorted[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
