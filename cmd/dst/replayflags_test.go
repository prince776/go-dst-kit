package main

import (
	"slices"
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
