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
	"strconv"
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
		if e.SetByTest {
			continue // the test sets it itself: nothing to ask of the user
		}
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
// run (the bundle's -dst.* flags, minus the ones that print or write, -short and
// the test's own).
type replayArgs struct {
	pkg   string
	build []string // "-race", "-tags", "x"
	test  []string // "-test.run", "^T$", "-dst.seed=2", ...
	// withheld are the flags the line lacks (bundle.Manifest.Withheld).
	withheld []string
}

func parseReplay(m bundle.Manifest) (replayArgs, error) {
	words, err := splitCommand(m.Replay)
	if err != nil {
		return replayArgs{}, err
	}
	if len(words) < 2 || words[0] != "go" || words[1] != "test" {
		return replayArgs{}, fmt.Errorf("the bundle's replay command isn't a go test command (%q): moments replay a go test binary", m.Replay)
	}
	a := replayArgs{withheld: m.Withheld}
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
		case w == "-short":
			a.test = append(a.test, "-test.short")
		case w == "-asan" || w == "-msan" || strings.HasPrefix(w, "-ldflags="):
			a.build = append(a.build, w)
		case w == "-args": // the test's own flags, to the end
			a.test = append(a.test, words[i+1:]...)
			i = len(words)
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

// warnWithheld says that the test binary runs without the flags the bundle
// names but doesn't hold ([bundle-withholds-values]).
func warnWithheld(withheld []string) {
	if len(withheld) > 0 {
		fmt.Fprintf(warn, "dst: warning: running without %s, which the failing run had: the bundle records names only, and if they matter the replay differs; the sweep's printed replay line has the values\n", strings.Join(withheld, ", "))
	}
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

func absDir(dir string) string {
	if a, err := filepath.Abs(dir); err == nil {
		return a
	}
	return dir
}

// goListReason is the first line of go's own complaint (not its "go
// list ...: exit status 1" header, and not its "go get" advice).
func goListReason(err error) string {
	_, rest, ok := strings.Cut(err.Error(), "\n")
	if !ok {
		return err.Error()
	}
	first, _, _ := strings.Cut(strings.TrimSpace(rest), "\n")
	return first
}

// sourceKey hashes what a test binary of pkg is built from: the package
// and build flags, the Go version and platform, and the contents of the Go
// files (and go.mod, go.sum) of every non-standard package it depends on,
// the kit's included. It also returns the package's directory, where the
// binary must run.
func sourceKey(ctx context.Context, dir string, a replayArgs) (key, pkgDir string, err error) {
	args := append([]string{"list", "-deps", "-test"}, a.build...)
	// Per package: the files its build reads (Go, cgo and the C family,
	// assembly, syso, embeds); and, after a second "|", the files only the
	// package under test's own test build reads (its _test.go files and
	// test embeds). A dependency's _test.go files are not part of the
	// binary, so only the package under test's are hashed.
	args = append(args, "-f", `{{if not .Standard}}{{.ImportPath}}|{{.Dir}}|{{join .GoFiles ","}},{{join .CgoFiles ","}},{{join .CFiles ","}},{{join .CXXFiles ","}},{{join .HFiles ","}},{{join .MFiles ","}},{{join .FFiles ","}},{{join .SFiles ","}},{{join .SysoFiles ","}},{{join .SwigFiles ","}},{{join .SwigCXXFiles ","}},{{join .EmbedFiles ","}}|{{join .TestGoFiles ","}},{{join .XTestGoFiles ","}},{{join .TestEmbedFiles ","}},{{join .XTestEmbedFiles ","}}{{end}}`, a.pkg)
	out, err := goOut(ctx, dir, args...)
	if err != nil {
		// Most often dst runs outside the module that has the test.
		return "", "", fmt.Errorf("go can't list the test's package %s from %s: run dst from the module that has the test, or pass -dir DIR (the module's directory)\n(go list said: %s)", a.pkg, absDir(dir), goListReason(err))
	}
	// The settings that change the binary without changing a source file.
	env, err := goOut(ctx, dir, "env", "GOVERSION", "GOOS", "GOARCH", "GOFLAGS", "CGO_ENABLED", "GOEXPERIMENT",
		"GOARM", "GOARM64", "GOAMD64", "GO386", "GOMIPS", "GOPPC64", "GORISCV64", "GOWASM",
		"CC", "CXX", "CGO_CFLAGS", "CGO_CPPFLAGS", "CGO_CXXFLAGS", "CGO_FFLAGS", "CGO_LDFLAGS")
	if err != nil {
		return "", "", err
	}
	h := sha256.New()
	fmt.Fprintf(h, "%s\n%v\n%s\n", a.pkg, a.build, env)
	var files []string
	seen := map[string]bool{}
	dirs := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		parts := strings.SplitN(line, "|", 4)
		if len(parts) != 4 {
			continue
		}
		path, d := strings.TrimSpace(strings.Split(parts[0], " ")[0]), parts[1]
		if path == a.pkg && pkgDir == "" {
			pkgDir = d
		}
		dirs[d] = true
		names := parts[2]
		if path == a.pkg || path == a.pkg+"_test" || path == a.pkg+".test" {
			names += "," + parts[3]
		}
		for _, f := range strings.Split(names, ",") {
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
	warnWithheld(a.withheld)
	cache := filepath.Join(bundleDir, ".dst-at")
	suffix := ".test"
	if slices.Contains(a.build, debugBuild) {
		suffix = ".debug.test" // another binary of the same sources: explain's and debug's don't evict each other
	}
	bin = filepath.Join(cache, key+suffix)
	if _, err := os.Stat(bin); err == nil {
		now := time.Now()
		os.Chtimes(bin, now, now) // in use: a concurrent dst's pruneOld spares it
		return bin, pkgDir, false, nil
	}
	if err := os.MkdirAll(cache, 0o755); err != nil {
		return "", "", false, err
	}
	// The binary is built under a temporary name; it takes its key's name
	// only if the sources still hash to that key after the build (an edit
	// during the build would otherwise be stored under the old key).
	for attempt := 0; ; attempt++ {
		tmp := filepath.Join(cache, fmt.Sprintf("%s.building-%d", key, os.Getpid()))
		args := append([]string{"test", "-c", "-o", tmp}, a.build...)
		args = append(args, a.pkg)
		if _, err := goOut(ctx, modDir, args...); err != nil {
			os.Remove(tmp)
			return "", "", false, err
		}
		if afterBuild != nil {
			afterBuild()
		}
		key2, _, err := sourceKey(ctx, modDir, a)
		if err != nil {
			os.Remove(tmp)
			return "", "", false, err
		}
		if key2 == key {
			if err := os.Rename(tmp, bin); err != nil {
				os.Remove(tmp)
				return "", "", false, err
			}
			break
		}
		os.Remove(tmp)
		if attempt == 2 {
			return "", "", false, fmt.Errorf("the sources of %s kept changing while dst built its test binary: run dst again when the edits are done", a.pkg)
		}
		key = key2
		bin = filepath.Join(cache, key+suffix)
		if _, err := os.Stat(bin); err == nil {
			return bin, pkgDir, false, nil
		}
	}
	pruneOld(cache, suffix, bin, time.Now())
	return bin, pkgDir, true, nil
}

// afterBuild is a test hook: called after the test binary is built, before
// its key is checked again.
var afterBuild func()

// pruneOld removes the cache's binaries (of this suffix, not keep) that
// are older than ten minutes: they are tens of megabytes each, but a
// binary another dst has just chosen (and is about to run) is newer than
// that, so a concurrent run with another key is not undercut.
func pruneOld(cache, suffix, keep string, now time.Time) {
	old, _ := filepath.Glob(filepath.Join(cache, "*"+suffix))
	for _, o := range old {
		if o == keep || !strings.HasSuffix(o, suffix) || suffix == ".test" && strings.HasSuffix(o, ".debug.test") {
			continue
		}
		if fi, err := os.Stat(o); err == nil && now.Sub(fi.ModTime()) > 10*time.Minute {
			os.Remove(o)
		}
	}
}

// DriftError is a replay that no longer plays the bundle's run.
type DriftError struct {
	Text string
	// Env names the variables the run read and that are set now: one of
	// them can have another value than when the seed failed (the bundle
	// keeps whether a variable was set, not its value).
	Env []string
}

func (e *DriftError) Error() string {
	cause := "an edited program, or a binary or toolchain that isn't the one that wrote it"
	if len(e.Env) > 0 {
		cause += ", or a variable the run read (" + strings.Join(e.Env, ", ") + ") that has another value than when the seed failed"
	}
	return "this code no longer plays the bundle's run (" + cause + "):\n" + e.Text
}

// driftLabels says which run is which in FirstDifference's text, which
// calls the two A and B (diff's bundles).
var driftLabels = strings.NewReplacer("    run A at", "    run A, the bundle's, at", "    run B at", "    run B, this replay, at")

// envNow lists the manifest's variables that are set now.
func envNow(m bundle.Manifest) []string {
	var out []string
	for _, e := range m.Env {
		if _, ok := os.LookupEnv(e.Name); ok && e.Set && !e.SetByTest {
			out = append(out, e.Name)
		}
	}
	return out
}

// capture replays the bundle's run to the start of step n and returns
// the cluster there ([at-is-the-step]); the run's hashes there are
// checked against the bundle's, and a difference is a *DriftError naming
// the first step that differs ([at-detects-drift]).
//
// The replay stops when ctx is done (a server's request gone or
// superseded): the test binary is killed.
func capture(ctx context.Context, b *bundle.Bundle, bundleDir, modDir string, n uint64, note io.Writer) (*bundle.At, error) {
	// A moment at the failing step or after it belongs to the bundle's run
	// only if the replay fails as it did (see confirmFails).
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
	if f := b.Manifest.Failure; f.Step > 0 && n >= f.Step {
		if err := confirmFails(ctx, b, bin, pkgDir, a); err != nil {
			return nil, err
		}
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
	// One line per Run that reached -dst.at: a subtest's replay runs its
	// parent's Run calls first. The state is the bundle's test's.
	var at bundle.At
	found := false
	for _, line := range bytes.Split(bytes.TrimSpace(data), []byte("\n")) {
		var one bundle.At
		if err := json.Unmarshal(line, &one); err != nil {
			return nil, fmt.Errorf("the test binary's state: %v", err)
		}
		if b.Manifest.Test == "" || one.Test == b.Manifest.Test {
			at, found = one, true
			break
		}
	}
	if !found {
		return nil, fmt.Errorf("the test binary wrote no state for %s", b.Manifest.Test)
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
		return nil, &DriftError{Text: driftLabels.Replace(text), Env: envNow(b.Manifest)}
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

// envNames is the variables the run read that the user's environment
// decides: those the test doesn't set itself.
func envNames(m bundle.Manifest) []string {
	var out []string
	for _, e := range m.Env {
		if !e.SetByTest {
			out = append(out, e.Name)
		}
	}
	return out
}

// failureName is how a failure reads in a sentence: its kind, and the
// check's name when it has one.
func failureName(kind, check string) string {
	if check != "" {
		return kind + " " + strconv.Quote(check)
	}
	return kind
}

// sameFailure reports whether a replay that failed with kind and check
// failed the way the bundle's run did. A bundle with no failure kind
// (written before the field) is taken to agree.
func sameFailure(m bundle.Manifest, kind, check string) bool {
	f := m.Failure
	return f.Kind == "" || f.Kind == kind && f.Check == check
}

// replayDiffers is the refusal for a replay that reaches the failing
// step and doesn't fail as the bundle's run did (got says how it ends).
// The bundle keeps the names of the variables the run read, never their
// values, so the kit can't tell a variable's value from the code
// (Truth first: both are named).
func replayDiffers(m bundle.Manifest, got string) error {
	cause := "the code differs (the bundle names no environment variable the run read)"
	if names := envNames(m); len(names) > 0 {
		cause = "an env var's value or the code differs (the bundle records names only: " + strings.Join(names, ", ") + ")"
	}
	if len(m.Withheld) > 0 {
		cause += ", or it needs a flag the bundle records by name only: " + strings.Join(m.Withheld, ", ")
	}
	return fmt.Errorf("the replay doesn't fail as the bundle's run did (%s, the bundle's run: %s): %s",
		got, failureName(m.Failure.Kind, m.Failure.Check), cause)
}

// envValuesNote is the line a replay to a moment before the failure
// carries when the run read variables the user's environment decides: the
// replay can't tell whether their values are the ones the seed failed
// with ("" when there are none).
func envValuesNote(m bundle.Manifest) string {
	if len(envNames(m)) == 0 {
		return ""
	}
	return "this replay can't confirm env values (the bundle records names only)"
}

// momentEnvNote is envValuesNote for a moment before the failing step
// (one at or after it is confirmed by the failure itself: confirmFails).
func momentEnvNote(m bundle.Manifest, step uint64) string {
	if m.Failure.Step > 0 && step >= m.Failure.Step {
		return ""
	}
	return envValuesNote(m)
}

// replayOutcome runs the bundle's test binary on the bundle's path, as
// its replay line does and without stopping, and returns how the run
// ends: failed, its kind and check. A replay of a subtest also runs the
// Run calls of its parent that come before it, so the record is the one of
// test (the bundle's test), not the first.
func replayOutcome(ctx context.Context, bin, pkgDir, test string, a replayArgs) (failed bool, kind, check string, err error) {
	tmp, err := os.MkdirTemp("", "dst-outcome")
	if err != nil {
		return false, "", "", err
	}
	defer os.RemoveAll(tmp)
	jsonFile := filepath.Join(tmp, "run.json")
	args := append(append([]string{}, a.test...), "-dst.json="+jsonFile, "-dst.bundle=off")
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = pkgDir
	var buf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &buf, &buf
	_ = cmd.Run() // a failing seed exits non-zero: the record says how it ended
	data, rerr := os.ReadFile(jsonFile)
	if rerr != nil {
		return false, "", "", fmt.Errorf("the replay of the bundle's run left no record: the test skipped, or ended before its Run.\nThe test binary printed:\n%s", lastBytes(buf.String(), 2000))
	}
	for _, line := range bytes.Split(data, []byte("\n")) {
		var rec struct {
			Kind    string `json:"kind"`
			Test    string `json:"test"`
			Outcome string `json:"outcome"`
			Failure *struct {
				Kind  string `json:"kind"`
				Check string `json:"check"`
			} `json:"failure"`
		}
		if json.Unmarshal(line, &rec) != nil || rec.Kind != "seed" || test != "" && rec.Test != test {
			continue
		}
		if rec.Outcome == "fail" && rec.Failure != nil {
			return true, rec.Failure.Kind, rec.Failure.Check, nil
		}
		return false, "", "", nil
	}
	return false, "", "", fmt.Errorf("the replay of the bundle's run wrote no seed record of %s", test)
}

// confirmFails is the check a command that replays to the failing step
// makes first: the replay of the bundle's path, to its end, fails as the
// bundle's run did. If it doesn't, an env var's value or the code differs,
// and the state at the step would belong to another run.
func confirmFails(ctx context.Context, b *bundle.Bundle, bin, pkgDir string, a replayArgs) error {
	failed, kind, check, err := replayOutcome(ctx, bin, pkgDir, b.Manifest.Test, a)
	if err != nil {
		return err
	}
	if !failed {
		return replayDiffers(b.Manifest, "it passes")
	}
	if !sameFailure(b.Manifest, kind, check) {
		return replayDiffers(b.Manifest, "it fails as "+failureName(kind, check))
	}
	return nil
}
