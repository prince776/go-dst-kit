package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/prince776/go-dst-kit/internal/bundle"
	"github.com/prince776/go-dst-kit/internal/why"
)

// Verifies: [env-checked-before-replay]
// Fails if: the commands and configurations dst hands out to run the
// seed elsewhere (dst debug -print, -vscode, and dst why's "look there"
// lines) lack the variables the run read (named, never with a value), so
// the test there plays another run or skips; or one carries a value that
// was in this process's environment.
func TestHandedOutCommandsCarryTheEnvNames(t *testing.T) {
	t.Setenv("KV_PLANT", "SECRET-VALUE")
	m := bundle.Manifest{Package: "example.com/p", Replay: `go test -run '^TestX$' -v example.com/p -dst.seed=3`,
		Env: []bundle.EnvVar{{Name: "KV_PLANT", Set: true}, {Name: "OTHER", Set: false}}}
	if got := debugCommand(m, 9); !strings.HasPrefix(got, "KV_PLANT=… dlv test ") || strings.Contains(got, "OTHER") || strings.Contains(got, "SECRET") {
		t.Errorf("-print: %s", got)
	}
	var out bytes.Buffer
	s := &debugSession{bin: "/x/y.debug.test", pkgDir: "/x", argv: []string{"-test.run", "^TestX$"}}
	if err := s.writeVSCode(&out, "n", m.Env); err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Configurations []struct{ Env map[string]string }
	}
	if err := json.Unmarshal(out.Bytes(), &cfg); err != nil || len(cfg.Configurations) != 1 {
		t.Fatalf("%v\n%s", err, out.String())
	}
	env := cfg.Configurations[0].Env
	if len(env) != 1 || env["KV_PLANT"] != envPlaceholder || strings.Contains(out.String(), "SECRET") {
		t.Errorf("-vscode env: %v\n%s", env, out.String())
	}
	o := WhyOutput{Test: "T", Bundle: "B", Env: bundle.EnvPrefix(m.Env), Answer: why.Answer{Curve: why.Curve{
		Verdict: why.CertainAfter, Window: &why.Gap{From: 4, To: 9}}}}
	out.Reset()
	writeWhy(&out, o)
	if !strings.Contains(out.String(), "look there: KV_PLANT=… dst explain B 9; KV_PLANT=… dst debug B 5") {
		t.Errorf("why's look-there line:\n%s", out.String())
	}
}

// Verifies: [explain-says-just-after]
// Fails if: the failure view (no moment) prints wakers read from the step
// list alone without saying that a timer or callback right after the step
// can be the real waker and that explain at a step says which; or says it
// when no waker was read that way.
func TestOfflineWakersSayWhatTheyCannotTell(t *testing.T) {
	x := Explanation{Test: "T", Path: "1", Kind: "fail", Message: "m",
		Workers: []Goroutine{{Name: "g", Where: "h", Waker: &bundle.AtWake{Step: 5, How: "step", By: "h/g#1"}}}}
	var out bytes.Buffer
	writeExplanation(&out, x)
	if s := out.String(); !strings.Contains(s, "read from the step list") || !strings.Contains(s, "dst explain DIR STEP") {
		t.Errorf("no note:\n%s", s)
	}
	x.Workers[0].Waker.How = "timer"
	out.Reset()
	writeExplanation(&out, x)
	if strings.Contains(out.String(), "read from the step list") {
		t.Errorf("a note for a timer waker:\n%s", out.String())
	}
}
