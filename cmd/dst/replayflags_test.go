package main

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"github.com/prince776/go-dst-kit/internal/bundle"
)

// Verifies: [replay-command] (the dst commands read the whole line)
// Fails if: -short, -ldflags or the test's own flags after -args are lost
// from, or taken for the package in, the test binary dst builds and runs;
// or the dlv line dst debug prints leaves them or -dst.strict out.
func TestReplayFlagsReachTheTools(t *testing.T) {
	m := bundle.Manifest{Package: "example.com/p", Tags: "x",
		Replay: `go test -race '-ldflags=-X main.v=1' -tags x -run '^TestX$' -v example.com/p -dst.seed=3 -dst.v -dst.strict -short -args '-bug=a b' -n=2`}
	a, err := parseReplay(m)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"-race", "-ldflags=-X main.v=1", "-tags", "x"}; a.pkg != "example.com/p" || !slices.Equal(a.build, want) {
		t.Errorf("package %q, build %q", a.pkg, a.build)
	}
	if want := []string{"-test.run", "^TestX$", "-dst.seed=3", "-dst.strict", "-test.short", "-bug=a b", "-n=2"}; !slices.Equal(a.test, want) {
		t.Errorf("test flags %q, want %q", a.test, want)
	}
	cmd := debugCommand(m, 9)
	words, err := splitCommand(cmd)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{"-dst.seed=3", "-dst.strict", "-test.short", "-bug=a b", "-n=2", "-dst.breakat=9"} {
		if !slices.Contains(words, w) {
			t.Errorf("%q is not in %q", w, cmd)
		}
	}
	// One word to the shell, and in it the ldflags one word to Delve.
	want := "--build-flags=-race '-ldflags=-X main.v=1' -tags=x " + debugBuild
	if !slices.Contains(words, want) {
		t.Errorf("the build flags: %q has no word %q", cmd, want)
	}
}

// Verifies: [replay-writes-bundle] (dst replay)
// Fails if: dst replay runs a line that would write a bundle over the one
// it replays, or puts its flag among the test's own, after -args.
func TestDSTReplayWritesNoBundle(t *testing.T) {
	got := noBundle([]string{"go", "test", "p", "-dst.seed=3", "-args", "-bug=1"})
	if want := []string{"go", "test", "p", "-dst.seed=3", "-dst.bundle=off", "-args", "-bug=1"}; !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
	got = noBundle([]string{"go", "test", "p", "-dst.seed=3"})
	if want := []string{"go", "test", "p", "-dst.seed=3", "-dst.bundle=off"}; !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
}

// Verifies: [bundle-withholds-values] (the dst commands), [bundle-names-env]
// Fails if: on a bundle that names flags it doesn't hold, dst explain
// doesn't say to give them again, dst replay runs the line without them,
// or the commands that run the test binary don't warn.
func TestWithheldFlagsAreNamed(t *testing.T) {
	dir := t.TempDir()
	b := &bundle.Bundle{Manifest: bundle.Manifest{Format: "dst-bundle/2.1", Package: "example.com/p", Test: "TestX", Seed: 3, Path: "3",
		Replay: "go test -run '^TestX$' -v example.com/p -dst.seed=3", Withheld: []string{"-ldflags", "-token"}, Env: []bundle.EnvVar{{Name: "a.b", Set: true}, {Name: "PLANTED_ENV", Set: true}}}}
	if err := bundle.Write(dir, b, nil); err != nil {
		t.Fatal(err)
	}
	const again = "add -ldflags=... before -run, -token=... after -args"
	var out, errw bytes.Buffer
	if code := run([]string{"explain", dir}, &out, &errw); code != 0 || !strings.Contains(out.String(), again) {
		t.Errorf("explain: exit %d\n%s%s", code, out.String(), errw.String())
	}
	const byHand = `the run also read "a.b", which no shell can assign`
	if !strings.Contains(out.String(), byHand) {
		t.Errorf("explain doesn't name the variable:\n%s", out.String())
	}
	out.Reset()
	errw.Reset()
	if code := run([]string{"replay", "-n", dir}, &out, &errw); code != 0 || !strings.Contains(out.String(), byHand) {
		t.Errorf("replay -n: exit %d\n%s", code, out.String())
	}
	if want := `PLANTED_ENV="${PLANTED_ENV?}" go test `; !strings.Contains(out.String(), want) {
		t.Errorf("replay -n: the line lacks %s:\n%s", want, out.String())
	}
	out.Reset()
	if code := run([]string{"replay", dir}, &out, &errw); code == 0 || !strings.Contains(out.String(), again) || !strings.Contains(errw.String(), "not run: the run had -ldflags, -token") {
		t.Errorf("replay: exit %d\n%s%s", code, out.String(), errw.String())
	}
	var warned bytes.Buffer
	prev := warn
	defer func() { warn = prev }()
	warn = &warned
	out.Reset()
	if code := run([]string{"debug", "-print", dir}, &out, &errw); code != 0 || !strings.Contains(warned.String(), "running without -ldflags, -token") || !strings.Contains(warned.String(), byHand) {
		t.Errorf("debug -print: exit %d, warned %q", code, warned.String())
	}
}
