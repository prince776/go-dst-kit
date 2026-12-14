package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/prince776/go-dst-kit/internal/bundle"
)

// checkEnv compares the environment variables the failing seed's run read
// (the bundle's Env: names, and whether each was set) with this process's,
// before a command replays the run: a variable that was set and isn't now
// (or the reverse) plays another run ([env-checked-before-replay]).
// command is the replaying command's text, e.g. "dst explain DIR MOMENT".
func checkEnv(m bundle.Manifest, command string) error {
	var gone, came []string // set then and unset now; unset then and set now
	for _, e := range m.Env {
		_, now := os.LookupEnv(e.Name)
		switch {
		case e.Set && !now:
			gone = append(gone, e.Name)
		case !e.Set && now:
			came = append(came, e.Name)
		}
	}
	if len(gone)+len(came) == 0 {
		return nil
	}
	var why, fix []string
	for _, n := range gone {
		why = append(why, n+", which was set when the seed failed and is unset now")
		fix = append(fix, "set it as it was, e.g. "+n+"=... "+command)
	}
	for _, n := range came {
		why = append(why, n+", which was unset when the seed failed and is set now")
		fix = append(fix, "unset it: env -u "+n+" "+command)
	}
	if len(why) > 1 {
		fix = []string{"set and unset them as they were, then run " + command + " again"}
	}
	return fmt.Errorf("the run read %s: %s", strings.Join(why, "; "), fix[0])
}

// replayArgs is a bundle's replay command, taken apart: the build flags a
// test binary needs, its package, and the test flags that reproduce the
// run (the bundle's -dst.* flags, minus the ones that print or write).
type replayArgs struct {
	pkg   string
	build []string // "-race", "-tags", "x"
	test  []string // "-test.run", "^T$", "-dst.seed=2", ...
}

func parseReplay(m bundle.Manifest) (replayArgs, error) {
	words, err := splitCommand(m.Replay)
	if err != nil {
		return replayArgs{}, err
	}
	if len(words) < 2 || words[0] != "go" || words[1] != "test" {
		return replayArgs{}, fmt.Errorf("the bundle's replay command isn't a go test command (%q): moments replay a go test binary", m.Replay)
	}
	var a replayArgs
	words = words[2:]
	for i := 0; i < len(words); i++ {
		w := words[i]
		switch {
		case w == "-race":
			a.build = append(a.build, "-race")
		case w == "-tags" && i+1 < len(words):
			a.build = append(a.build, "-tags", words[i+1])
			i++
		case strings.HasPrefix(w, "-tags="):
			a.build = append(a.build, w)
		case w == "-run" && i+1 < len(words):
			a.test = append(a.test, "-test.run", words[i+1])
			i++
		case w == "-v":
		case strings.HasPrefix(w, "-dst."):
			name, _, _ := strings.Cut(w, "=")
			switch name {
			case "-dst.v", "-dst.json", "-dst.at", "-dst.athash", "-dst.bundle", "-dst.breakat":
			default:
				a.test = append(a.test, w)
			}
		case !strings.HasPrefix(w, "-") && a.pkg == "":
			a.pkg = w
		}
	}
	if a.pkg == "" {
		return replayArgs{}, fmt.Errorf("the bundle's replay command names no package (%q)", m.Replay)
	}
	return a, nil
}

// goOut runs go in dir and returns its stdout.
func goOut(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "go", args...)
	cmd.Dir = dir
	var so, se bytes.Buffer
	cmd.Stdout, cmd.Stderr = &so, &se
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("go %s: %v\n%s", strings.Join(args, " "), err, strings.TrimSpace(se.String()))
	}
	return so.String(), nil
}

// sourceKey hashes what a test binary of pkg is built from: the package
// and build flags, the Go version and platform, and the contents of the Go
// files (and go.mod, go.sum) of every non-standard package it depends on,
// the kit's included. It also returns the package's directory, where the
// binary must run.
func sourceKey(ctx context.Context, dir string, a replayArgs) (key, pkgDir string, err error) {
	args := append([]string{"list", "-deps", "-test"}, a.build...)
	args = append(args, "-f", `{{if not .Standard}}{{.ImportPath}}|{{.Dir}}|{{join .GoFiles ","}},{{join .CgoFiles ","}},{{join .SFiles ","}},{{join .EmbedFiles ","}},{{join .TestGoFiles ","}},{{join .XTestGoFiles ","}}{{end}}`, a.pkg)
	out, err := goOut(ctx, dir, args...)
	if err != nil {
		return "", "", err
	}
	env, err := goOut(ctx, dir, "env", "GOVERSION", "GOOS", "GOARCH", "GOFLAGS", "CGO_ENABLED")
	if err != nil {
		return "", "", err
	}
	h := sha256.New()
	fmt.Fprintf(h, "%s\n%v\n%s\n", a.pkg, a.build, env)
	var files []string
	seen := map[string]bool{}
	dirs := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		parts := strings.SplitN(line, "|", 3)
		if len(parts) != 3 {
			continue
		}
		path, d := strings.TrimSpace(strings.Split(parts[0], " ")[0]), parts[1]
		if path == a.pkg && pkgDir == "" {
			pkgDir = d
		}
		dirs[d] = true
		for _, f := range strings.Split(parts[2], ",") {
			if f != "" && !filepath.IsAbs(f) && !seen[filepath.Join(d, f)] {
				seen[filepath.Join(d, f)] = true
				files = append(files, filepath.Join(d, f))
			}
		}
	}
	if d, err := goOut(ctx, dir, "env", "GOMOD"); err == nil {
		for _, mod := range []string{"go.mod", "go.sum"} {
			p := filepath.Join(filepath.Dir(strings.TrimSpace(d)), mod)
			if _, err := os.Stat(p); err == nil && !seen[p] {
				seen[p] = true
				files = append(files, p)
			}
		}
	}
	if pkgDir == "" {
		return "", "", fmt.Errorf("go list found no package %s in %s (run dst from the module that has the test, or pass -dir)", a.pkg, dir)
	}
	sort.Strings(files)
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			return "", "", err
		}
		fmt.Fprintf(h, "%s %d\n", f, len(data))
		h.Write(data)
	}
	return hex.EncodeToString(h.Sum(nil))[:20], pkgDir, nil
}

// testBinary is the test binary of the bundle's package, built once and
// kept in the bundle's directory, named by the key of what it is built
// from: a code edit or another toolchain builds another. built is false
// when the binary was there already.
func testBinary(ctx context.Context, bundleDir, modDir string, a replayArgs) (bin, pkgDir string, built bool, err error) {
	key, pkgDir, err := sourceKey(ctx, modDir, a)
	if err != nil {
		return "", "", false, err
	}
	bundleDir, err = filepath.Abs(bundleDir)
	if err != nil {
		return "", "", false, err
	}
	cache := filepath.Join(bundleDir, ".dst-at")
	suffix := ".test"
	if slices.Contains(a.build, debugBuild) {
		suffix = ".debug.test" // another binary of the same sources: explain's and debug's don't evict each other
	}
	bin = filepath.Join(cache, key+suffix)
	if _, err := os.Stat(bin); err == nil {
		return bin, pkgDir, false, nil
	}
	if err := os.MkdirAll(cache, 0o755); err != nil {
		return "", "", false, err
	}
	abs, err := filepath.Abs(bin)
	if err != nil {
		return "", "", false, err
	}
	args := append([]string{"test", "-c", "-o", abs}, a.build...)
	args = append(args, a.pkg)
	if _, err := goOut(ctx, modDir, args...); err != nil {
		return "", "", false, err
	}
	// Only the newest binary is kept: they are tens of megabytes.
	old, _ := filepath.Glob(filepath.Join(cache, "*"+suffix))
	for _, o := range old {
		if o != abs && strings.HasSuffix(o, suffix) && (suffix == ".debug.test" || !strings.HasSuffix(o, ".debug.test")) {
			os.Remove(o)
		}
	}
	return bin, pkgDir, true, nil
}

// DriftError is a replay that no longer plays the bundle's run.
type DriftError struct{ Text string }

func (e *DriftError) Error() string {
	return "this code no longer plays the bundle's run (an edited program, or a binary or toolchain that isn't the one that wrote it):\n" + e.Text
}

// capture replays the bundle's run to the start of step n and returns
// the cluster there ([at-is-the-step]); the run's hashes there are
// checked against the bundle's, and a difference is a *DriftError naming
// the first step that differs ([at-detects-drift]).
//
// The replay stops when ctx is done (a server's request gone or
// superseded): the test binary is killed.
func capture(ctx context.Context, b *bundle.Bundle, bundleDir, modDir string, n uint64, note io.Writer) (*bundle.At, error) {
	a, err := parseReplay(b.Manifest)
	if err != nil {
		return nil, err
	}
	if note == nil {
		note = io.Discard
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()
	t0 := time.Now()
	bin, pkgDir, built, err := testBinary(ctx, bundleDir, modDir, a)
	if err != nil {
		return nil, err
	}
	if built {
		fmt.Fprintf(note, "built the test binary in %v (kept in %s)\n", time.Since(t0).Round(time.Millisecond), filepath.Dir(bin))
	}
	tmp, err := os.MkdirTemp("", "dst-at")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	jsonFile := filepath.Join(tmp, "at.json")
	args := append([]string{}, a.test...)
	args = append(args, fmt.Sprintf("-dst.at=%d", n), "-dst.json="+jsonFile, "-dst.bundle=off")
	checked := false
	if n >= 1 && n <= uint64(len(b.Steps)) {
		s := b.Steps[n-1]
		args = append(args, fmt.Sprintf("-dst.athash=%x:%x", s.Hash, s.Streams))
		checked = true
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = pkgDir
	var buf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &buf, &buf
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("the test binary failed: %v\n%s", err, lastBytes(buf.String(), 2000))
	}
	data, err := os.ReadFile(jsonFile)
	if err != nil {
		return nil, fmt.Errorf("the test's run never reached the step: the test skipped, passed, or ended before it.\n"+
			"A test that reads the environment (a variable that plants a bug or picks a configuration) needs it set for dst as for the seed's replay line,\n"+
			"for example: SOME_VAR=value dst explain DIR MOMENT. An edited program can also end sooner.\n"+
			"The test binary printed:\n%s", lastBytes(buf.String(), 2000))
	}
	var at bundle.At
	if err := json.Unmarshal(bytes.TrimSpace(data), &at); err != nil {
		return nil, fmt.Errorf("the test binary's state: %v", err)
	}
	switch {
	case at.Checked == "differs":
		cut := min(n, uint64(len(b.Steps)))
		mine := at.Steps
		if uint64(len(mine)) > cut {
			mine = mine[:cut]
		}
		text, same := bundle.FirstDifference(b.Steps[:cut], mine)
		if same {
			text = "  the hashes differ at the step, but the step logs up to it agree"
		}
		return nil, &DriftError{text}
	case !at.Reached:
		return nil, fmt.Errorf("the run ended after %d steps, before step %d", at.TotalSteps, n)
	case !checked:
		fmt.Fprintln(note, "warning: the bundle has no step log (before dst-bundle/2.1): the replay isn't checked against it")
	}
	return &at, nil
}

func lastBytes(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) > n {
		return "..." + s[len(s)-n:]
	}
	return s
}
