package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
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
	if got := debugCommand(m, 9); !strings.HasPrefix(got, "KV_PLANT=\"${KV_PLANT?}\" dlv test ") || strings.Contains(got, "OTHER") || strings.Contains(got, "SECRET") {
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
	if !strings.Contains(out.String(), "look there: KV_PLANT=\"${KV_PLANT?}\" dst explain B 9; KV_PLANT=\"${KV_PLANT?}\" dst debug B 5") {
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
	if s := out.String(); !strings.Contains(s, "written before it recorded how") || !strings.Contains(s, "dst explain DIR STEP") {
		t.Errorf("no note:\n%s", s)
	}
	x.Workers[0].Waker.How = "timer"
	out.Reset()
	writeExplanation(&out, x)
	if strings.Contains(out.String(), "written before it recorded how") {
		t.Errorf("a note for a timer waker:\n%s", out.String())
	}
}

// Verifies: [explain-says-just-after]
// Fails if: the offline explain's waker, read from a step list that
// records how goroutines were woken, words a callback's wake as the step
// goroutine's own (it must say a callback, with no waker named), or a
// goroutine's wake as anything but "by" that goroutine, or hedges ("step")
// for a bundle that has the record.
func TestOfflineWakerUsesWokeHow(t *testing.T) {
	steps := []bundle.Step{
		{Goroutine: "h/a#1", Woke: "+h/a#1 +h/b#2", WokeHow: "++"},
		{Goroutine: "h/b#2", Woke: "h/a#1", WokeHow: "t"},
		{Goroutine: "h/a#1", Woke: "h/b#2", WokeHow: "c"},
	}
	if w := wakerFromSteps(steps, "h/a#1", 2); w == nil || w.How != "task" || w.By != "h/a#1" || w.Step != 1 {
		t.Errorf("a goroutine's wake: %+v", w)
	}
	w := wakerFromSteps(steps, "h/b#2", 3)
	if w == nil || w.How != "callback" || w.By != "" || w.Step != 2 {
		t.Fatalf("a callback's wake: %+v", w)
	}
	if got := w.Text(); strings.Contains(got, "or a timer or callback right after it") {
		t.Errorf("the offline text still hedges: %s", got)
	}
	steps[2].WokeHow = ""
	if w := wakerFromSteps(steps, "h/b#2", 3); w == nil || w.How != "step" {
		t.Errorf("an earlier bundle: %+v", w)
	}
}

// Verifies: [timeline-serves-explain]
// Fails if: the server answers a request the browser marks cross-site
// (a blind <img> GET from another page, which carries no Origin); or
// refuses a same-origin one; or why accepts -k 0, -grid 0, -budget 0,
// -needs 0 (which would silently mean the default); or a printed command
// leaves a shell metacharacter (^ $ ( ) * ; & |) unquoted.
func TestSmallToolHardening(t *testing.T) {
	s := newTimelineServer(&bundle.Bundle{}, "/x", ".", io.Discard)
	s.explain = func(context.Context, string) (Explanation, error) { return Explanation{Step: 3}, nil }
	base := serveFor(t, s)
	get := func(site string) int {
		req, _ := http.NewRequest("GET", base+"/api/explain?moment=3", nil)
		if site != "" {
			req.Header.Set("Sec-Fetch-Site", site)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if c := get("cross-site"); c != 403 {
		t.Errorf("cross-site: %d, want 403", c)
	}
	if c := get("same-origin"); c != 200 {
		t.Errorf("same-origin: %d, want 200", c)
	}
	for _, f := range []string{"-k", "-grid", "-budget", "-needs"} {
		var out, errw bytes.Buffer
		if code := run([]string{"why", "nowhere", f, "0"}, &out, &errw); code == 0 || !strings.Contains(errw.String(), f+" is 1 or more") {
			t.Errorf("why %s 0: exit %d\n%s", f, code, errw.String())
		}
	}
	for _, c := range []struct{ in, want string }{
		{"^TestX$", "'^TestX$'"}, {"a;b", "'a;b'"}, {"a|b", "'a|b'"}, {"plain/path=1@2", "plain/path=1@2"}, {"it's", `'it'\''s'`},
	} {
		if got := quoteIf(c.in); got != c.want {
			t.Errorf("quoteIf(%q) = %s, want %s", c.in, got, c.want)
		}
	}
}

// Verifies: [debug-starts-delve]
// Fails if: dst debug exits 0 when Delve itself exits with an error.
func TestDebugExitsWithDelvesFailure(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a test binary")
	}
	dir := bundleFor(t, "TestFixtureCounter", counter)
	t.Setenv("DST_FIXTURE", "1")
	fake := filepath.Join(t.TempDir(), "dlv")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\nif [ \"$1\" = version ]; then echo 'Version: 1.27.2'; exit 0; fi\nexit 3\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DST_DLV", fake)
	var out, errw bytes.Buffer
	if code := run([]string{"debug", dir, "-dir", "."}, &out, &errw); code != 3 {
		t.Errorf("exit %d, want Delve's 3\n%s", code, errw.String())
	}
}
