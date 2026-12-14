// Command checksamples checks that every Go sample on the site is
// compiled code.
//
// It fails if a page has a ```go block written inline (samples live in
// site/snippets or examples and are included with <<< @/path#region), or
// if an include names a file or region that doesn't exist. CI then vets
// the snippets module and the examples, so each sample builds.
//
// The README can't include a file, so its Go block carries a marker,
// <!-- sample: snippets/PATH#REGION ... -->, on the line before it, and
// must equal that region exactly.
//
//	checksamples --recorded   also rerun every recorded output block and
//	                          compare it with what the code prints now
//	checksamples --record     rerun them and rewrite the lines that changed
//
// A recorded block is a ```text block after a marker line,
// <!-- recorded: DIR -->, DIR relative to the repository, or
// <!-- recorded: DIR | COMMAND --> for a block that shows output only.
// Each "$ " line in it is a command, run in DIR (a leading "dst", after
// any VAR=value words, is the
// repository's cmd/dst; "go install" lines are skipped); the lines after
// it are an excerpt of its output: each must match a line of the output,
// in order ("..." lines and lines left out are elisions; a line ending in
// "..." is cut short; a long line may be wrapped onto more-indented
// lines). Lines are compared with leading space and runs of spaces
// ignored, a "file_test.go:N: " prefix and the repository's path dropped,
// and wall-clock values masked (a sweep's "in 1.2s (343x)", a test's
// "(0.20s)", a package's "ok ... 0.6s"), a bundle's temp dir before
// dst-bundles/ masked, and in a failing sweep's "N seeds from F: ...
// steps" line the count, simulated time and steps masked (they follow the
// worker count: the sweep stops starting seeds at its first failure); "…"
// in a page line matches anything. A path written ".../TestX/N" with "…"
// in a command is the bundle an earlier command of the page printed.
//
// Run it from anywhere in the repository.
package main

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/prince776/go-dst-kit/tools/internal/repo"
)

func main() {
	root, err := repo.Root()
	if err != nil {
		fmt.Fprintln(os.Stderr, "checksamples:", err)
		os.Exit(2)
	}
	args := os.Args[1:]
	var mode recordMode
	switch {
	case slices.Contains(args, "--record"):
		mode = rerecord
	case slices.Contains(args, "--recorded"):
		mode = compare
	}
	os.Exit(run(root, mode, os.Stdout))
}

type recordMode int

const (
	skipRecorded recordMode = iota
	compare
	rerecord
)

var (
	reInlineGo = regexp.MustCompile("^\\s*```go\\b")
	reInclude  = regexp.MustCompile(`^\s*<<< @/(\S+?)(?:#(\S+))?(?:\{.*\})?\s*$`)
	reSample   = regexp.MustCompile(`^<!-- sample: (\S+?)#(\S+)\b.*-->$`)
	reRecorded = regexp.MustCompile(`^<!-- recorded: (\S+)(?: \| (.+?))? -->$`)
	reFailing  = regexp.MustCompile(`\bseed [0-9]+ failed`)
	reBundle   = regexp.MustCompile(`bundle: (\S+)`)
	// reDstCmd is a command that runs dst, after any VAR=value words
	// ("KV_PLANT=X dst explain ..."): group 1 is the assignments, and
	// group 1's end is where "dst" starts.
	reDstCmd = regexp.MustCompile(`^((?:[A-Za-z_][A-Za-z0-9_]*=\S* )*)dst `)
	reElided = regexp.MustCompile(`/\S*…(/\S+)`)
)

func run(root string, mode recordMode, stdout io.Writer) int {
	site := filepath.Join(root, "site")
	var bad []string
	pages, err := sitePages(site)
	if err != nil {
		fmt.Fprintln(stdout, err)
		return 1
	}
	for _, md := range pages {
		rel := relTo(site, md)
		for n, line := range splitLines(read(md)) {
			if reInlineGo.MatchString(line) {
				bad = append(bad, fmt.Sprintf("%s:%d: an inline Go block: put it in snippets/ and include it", rel, n+1))
			}
			m := reInclude.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			path, region := filepath.Join(site, m[1]), m[2]
			if !isFile(path) {
				bad = append(bad, fmt.Sprintf("%s:%d: %s: no such file", rel, n+1, m[1]))
				continue
			}
			if region != "" {
				src, q := read(path), regexp.QuoteMeta(region)
				if !regexp.MustCompile(`(?m)//\s*#region `+q+`\s*$`).MatchString(src) ||
					!regexp.MustCompile(`(?m)//\s*#endregion `+q+`\s*$`).MatchString(src) {
					bad = append(bad, fmt.Sprintf("%s:%d: %s: no region %s", rel, n+1, m[1], region))
				}
			}
		}
	}
	bad = append(bad, readme(root, site)...)
	if mode != skipRecorded {
		bad = append(bad, recorded(root, site, mode == rerecord, stdout)...)
	}
	for _, b := range bad {
		fmt.Fprintln(stdout, b)
	}
	if len(bad) > 0 {
		return 1
	}
	return 0
}

// readme checks the README's Go blocks against their sample regions.
func readme(root, site string) []string {
	var bad []string
	lines := splitLines(read(filepath.Join(root, "README.md")))
	for n1, line := range lines {
		n := n1 + 1 // 1-based, as the messages give it
		m := reSample.FindStringSubmatch(line)
		if m == nil {
			if reInlineGo.MatchString(line) && !(n > 1 && strings.HasPrefix(lines[n-2], "<!-- sample:")) {
				bad = append(bad, fmt.Sprintf("README.md:%d: a Go block without a sample marker", n))
			}
			continue
		}
		path, region := filepath.Join(site, m[1]), m[2]
		q := regexp.QuoteMeta(region)
		src := ""
		if isFile(path) {
			src = read(path)
		}
		r := regexp.MustCompile(`(?ms)^//\s*#region ` + q + `\n(.*?)^//\s*#endregion ` + q + `\s*$`).FindStringSubmatch(src)
		if r == nil {
			bad = append(bad, fmt.Sprintf("README.md:%d: %s: no region %s", n, m[1], region))
			continue
		}
		if n >= len(lines) || lines[n] != "```go" {
			bad = append(bad, fmt.Sprintf("README.md:%d: the sample marker isn't followed by a Go block", n))
			continue
		}
		end := index(lines, "```", n+1)
		if strings.TrimRight(strings.Join(lines[n+1:end], "\n"), " \t\n\r\v\f") != strings.TrimRight(r[1], " \t\n\r\v\f") {
			bad = append(bad, fmt.Sprintf("README.md:%d: the Go block differs from %s#%s: copy the region in", n+1, m[1], region))
		}
	}
	return bad
}

// ---- recorded outputs ----

type sub struct {
	re  *regexp.Regexp
	rep string
}

var (
	wall = []sub{
		{regexp.MustCompile(`simulated in [0-9.]+(?:ns|µs|us|ms|s|m[0-9.]*s|h[0-9m.]*s)? \([0-9]+x\)`), "simulated in <wall>"},
		{regexp.MustCompile(`^(--- (?:PASS|FAIL|SKIP): \S+) \([0-9.]+s\)`), "${1} (<wall>)"},
		{regexp.MustCompile(`^((?:ok|FAIL)\s+\S+)\s+[0-9.]+s$`), "${1} <wall>"},
	}
	prefix = regexp.MustCompile(`^\s*\S+_test\.go:[0-9]+: `)
	// A bundle's directory: the temp dir before dst-bundles/ is the OS's
	// (/var/folders/... on macOS, /tmp on Linux).
	bundles = regexp.MustCompile(`/\S*/dst-bundles/`)
	// A failing sweep's summary: it stops starting seeds at the first
	// failure, so how many had started (and their simulated time and
	// steps) follows the worker count and timing. Its first failing seed
	// doesn't: every lower seed had started.
	stopped = regexp.MustCompile(`^[0-9]+ (seeds? from [0-9]+:) \S+ simulated in <wall>, [0-9]+ steps$`)
	digits  = regexp.MustCompile(`[0-9a-f]*[0-9][0-9a-f.]*`)
)

// norm is a line as compared: no file:line prefix, spaces collapsed, wall
// time and temp dirs masked, and a failing sweep's seed count.
func norm(line string, failing bool) string {
	line = strings.Join(strings.Fields(prefix.ReplaceAllString(line, "")), " ")
	for _, w := range wall {
		line = w.re.ReplaceAllString(line, w.rep)
	}
	line = bundles.ReplaceAllString(line, "…/dst-bundles/")
	if failing {
		line = stopped.ReplaceAllString(line, "… ${1} … simulated in <wall>, … steps")
	}
	return line
}

// shape is a line with every number replaced: what --record matches a
// changed line by.
func shape(line string) string { return digits.ReplaceAllString(norm(line, false), "#") }

func matches(page, out string, failing bool) bool {
	p := norm(page, failing)
	if strings.HasSuffix(p, "...") { // a line cut short
		p = p[:len(p)-3] + "…"
	}
	if !strings.Contains(p, "…") {
		return p == norm(out, failing)
	}
	parts := strings.Split(p, "…")
	for i, x := range parts {
		parts[i] = regexp.QuoteMeta(x)
	}
	return regexp.MustCompile(`^(?:` + strings.Join(parts, ".*?") + `)$`).MatchString(norm(out, failing))
}

type cmdOut struct {
	cmd     string
	excerpt []int
	lines   []string
}

type command struct {
	cmd     string
	excerpt []int
}

// runBlock runs a block's commands. bundleDirs collects the bundle
// directories the page's commands printed, for a later command's
// ".../TestX/N".
func runBlock(root string, cmds []command, cwd string, env []string, dstbin string, bundleDirs *[]string) []cmdOut {
	var out []cmdOut
	for _, c := range cmds {
		if strings.HasPrefix(c.cmd, "go install ") {
			out = append(out, cmdOut{c.cmd, c.excerpt, nil})
			continue
		}
		real := c.cmd
		if m := reDstCmd.FindStringSubmatchIndex(real); m != nil {
			real = real[:m[3]] + dstbin + real[m[3]+3:]
		}
		for _, m := range reElided.FindAllStringSubmatch(c.cmd, -1) {
			var dirs []string
			for _, b := range *bundleDirs {
				if strings.HasSuffix(b, m[1]) {
					dirs = append(dirs, b)
				}
			}
			if len(dirs) > 0 {
				real = strings.ReplaceAll(real, m[0], dirs[len(dirs)-1])
			}
		}
		cmd := exec.Command("bash", "-c", real)
		cmd.Dir, cmd.Env = cwd, env
		var so, se strings.Builder
		cmd.Stdout, cmd.Stderr = &so, &se
		cmd.Start()
		done := make(chan struct{})
		go func() { cmd.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(600 * time.Second):
			cmd.Process.Kill()
			<-done
		}
		text := so.String() + se.String()
		lines := splitLines(strings.ReplaceAll(text, root+"/", ""))
		for _, m := range reBundle.FindAllStringSubmatch(text, -1) {
			*bundleDirs = append(*bundleDirs, m[1])
		}
		out = append(out, cmdOut{c.cmd, c.excerpt, lines})
	}
	return out
}

func recorded(root, site string, update bool, stdout io.Writer) []string {
	tmp, err := os.MkdirTemp("", "recorded-")
	if err != nil {
		return []string{err.Error()}
	}
	defer os.RemoveAll(tmp)
	// Every run fresh: a cached one names an old bundle.
	env := append(os.Environ(), "TMPDIR="+tmp, "GOFLAGS=-count=1")
	dstbin := filepath.Join(tmp, "dst")
	b := exec.Command("go", "build", "-o", dstbin, "./cmd/dst")
	b.Dir = root
	if out, err := b.CombinedOutput(); err != nil {
		return []string{"building cmd/dst: " + strings.TrimSpace(string(out))}
	}
	var problems []string
	changed := 0
	pages, _ := sitePages(site)
	for _, md := range pages {
		lines := splitLines(read(md))
		rel := relTo(site, md)
		dirty := false
		var bundleDirs []string
		for n, line := range lines {
			m := reRecorded.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			start := n + 1
			if start >= len(lines) || lines[start] != "```text" {
				problems = append(problems, fmt.Sprintf("%s:%d: the recorded marker isn't followed by a text block", rel, n+1))
				continue
			}
			end := index(lines, "```", start+1)
			var cmds []command
			if m[2] != "" {
				cmds = append(cmds, command{cmd: m[2]})
			}
			for i := start + 1; i < end; i++ {
				if strings.HasPrefix(lines[i], "$ ") {
					cmds = append(cmds, command{cmd: lines[i][2:]})
				} else if t := strings.TrimSpace(lines[i]); len(cmds) > 0 && t != "" && t != "..." && t != "…" {
					cmds[len(cmds)-1].excerpt = append(cmds[len(cmds)-1].excerpt, i)
				}
			}
			for _, r := range runBlock(root, cmds, filepath.Join(root, m[1]), env, dstbin, &bundleDirs) {
				out := r.lines
				failing := slices.ContainsFunc(out, reFailing.MatchString)
				at := 0
				skip := map[int]bool{}
				find := func(from int, ok func(o string) bool) int {
					for k := from; k < len(out); k++ {
						if ok(out[k]) {
							return k
						}
					}
					return -1
				}
				for x, i := range r.excerpt {
					if skip[i] {
						continue
					}
					if j := find(at, func(o string) bool { return matches(lines[i], o, failing) }); j >= 0 {
						at = j + 1
						continue
					}
					// A long output line the page wraps: this line and its
					// more-indented continuations, joined.
					var cont []int
					for _, i2 := range r.excerpt[x+1:] {
						prev := i
						if len(cont) > 0 {
							prev = cont[len(cont)-1]
						}
						if i2 != prev+1 || indent(lines[i2]) <= indent(lines[i]) {
							break
						}
						cont = append(cont, i2)
					}
					joinedC, joinedJ := 0, -1
					for c := len(cont); c > 0; c-- {
						parts := []string{strings.TrimSpace(lines[i])}
						for _, k := range cont[:c] {
							parts = append(parts, strings.TrimSpace(lines[k]))
						}
						text := strings.Join(parts, " ")
						if j := find(at, func(o string) bool { return matches(text, o, failing) }); j >= 0 {
							joinedC, joinedJ = c, j
							break
						}
					}
					if joinedJ >= 0 {
						for _, k := range cont[:joinedC] {
							skip[k] = true
						}
						at = joinedJ + 1
						continue
					}
					k := find(at, func(o string) bool { return shape(o) == shape(lines[i]) })
					where := fmt.Sprintf("%s:%d (the block at line %d, $ %s)", rel, i+1, start+1, r.cmd)
					if k < 0 {
						problems = append(problems, fmt.Sprintf("%s: no line of the output matches\n    page: %s", where, strings.TrimSpace(lines[i])))
						continue
					}
					now := strings.TrimSpace(prefix.ReplaceAllString(out[k], ""))
					if update {
						lines[i] = lines[i][:len(lines[i])-len(strings.TrimLeft(lines[i], " \t\n\r\v\f"))] + now
						dirty = true
						changed++
					} else {
						problems = append(problems, fmt.Sprintf("%s: stale\n    page: %s\n    now:  %s", where, strings.TrimSpace(lines[i]), now))
					}
					at = k + 1
				}
			}
		}
		if dirty {
			os.WriteFile(md, []byte(strings.Join(lines, "\n")+"\n"), 0o644)
		}
	}
	if update {
		fmt.Fprintf(stdout, "re-recorded %d lines\n", changed)
	}
	return problems
}

// sitePages is every .md under site but node_modules and .vitepress, in
// path order.
func sitePages(site string) ([]string, error) {
	var out []string
	err := filepath.WalkDir(site, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == "node_modules" || d.Name() == ".vitepress") {
			return filepath.SkipDir
		}
		if !d.IsDir() && strings.HasSuffix(path, ".md") {
			out = append(out, path)
		}
		return nil
	})
	return out, err
}

// splitLines is Python's str.splitlines for text with \n line ends: no
// empty last line for a final newline.
func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}

func indent(s string) int { return len(s) - len(strings.TrimLeft(s, " \t\n\r\v\f")) }

func index(lines []string, s string, from int) int {
	for i := from; i < len(lines); i++ {
		if lines[i] == s {
			return i
		}
	}
	return len(lines)
}

func relTo(base, path string) string {
	rel, _ := filepath.Rel(base, path)
	return filepath.ToSlash(rel)
}

func read(f string) string {
	b, _ := os.ReadFile(f)
	return string(b)
}

func isFile(f string) bool {
	st, err := os.Stat(f)
	return err == nil && st.Mode().IsRegular()
}
