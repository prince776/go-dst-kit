package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/prince776/go-dst-kit/internal/bundle"
)

// Verifies: [trace-takes-moments]
// Fails if: trace -at MOMENT -around N cuts the moment's own step (a step
// with several events shows only some), -around 0 means the default,
// -at with -from/-to is silently accepted, -at 1s isn't told to write
// t=1s, or -kind is applied after the window (so the window holds
// events of other kinds).
func TestTraceAtKeepsItsStep(t *testing.T) {
	dir := bundleFor(t, "TestFixtureLedger", ledger)
	b, _ := bundle.Read(dir)
	per := map[uint64]int{}
	for _, e := range b.Events {
		per[e.Step]++
	}
	var step uint64
	for s, n := range per {
		if n >= 3 && (step == 0 || s < step) {
			step = s
		}
	}
	if step == 0 {
		t.Skip("no step with 3 events")
	}
	trace := func(args ...string) (string, int) {
		var out bytes.Buffer
		code := run(append([]string{"trace", dir, "-json"}, args...), &out, &out)
		return out.String(), code
	}
	count := func(s string, step uint64) (n, total int) {
		for _, l := range strings.Split(strings.TrimSpace(s), "\n") {
			var e bundle.Event
			if json.Unmarshal([]byte(l), &e) == nil {
				total++
				if e.Step == step {
					n++
				}
			}
		}
		return
	}
	out, code := trace("-at", fmt.Sprint(step), "-around", "0")
	if n, total := count(out, step); code != 0 || n != per[step] || total != n {
		t.Errorf("-around 0 at step %d: exit %d, %d of its %d events, %d shown\n%s", step, code, n, per[step], total, out)
	}
	out, _ = trace("-at", fmt.Sprint(step), "-around", "1")
	if n, total := count(out, step); n != per[step] || total > n+2 || total == n && step > 1 {
		t.Errorf("-around 1: %d of %d events of the step, %d shown", n, per[step], total)
	}
	if out, code := trace("-at", fmt.Sprint(step), "-from", "1"); code == 0 || !strings.Contains(out, "-from") {
		t.Errorf("-at with -from: exit %d\n%s", code, out)
	}
	if out, code := trace("-at", "1s"); code == 0 || !strings.Contains(out, "t=1s") {
		t.Errorf("-at 1s: exit %d\n%s", code, out)
	}
	k := b.Events[len(b.Events)/2].Kind
	out, _ = trace("-at", fmt.Sprint(step), "-around", "2", "-kind", k)
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		var e bundle.Event
		if json.Unmarshal([]byte(l), &e) == nil && e.Kind != k {
			t.Errorf("-kind %s let %q through", k, e.Kind)
		}
	}
}

// Verifies: [moment-names-its-step]
// Fails if: a relative moment (-1, +3) as an argument is read as a flag,
// or a flag's value that looks like one (-around -1) isn't the flag's.
func TestParseTakesRelativeMoments(t *testing.T) {
	mk := func() (*flag.FlagSet, *int, *bool) {
		fs := flag.NewFlagSet("x", flag.ContinueOnError)
		n := fs.Int("n", 0, "")
		v := fs.Bool("v", false, "")
		return fs, n, v
	}
	for _, c := range []struct {
		args []string
		pos  []string
		n    int
		v    bool
	}{
		{[]string{"dir", "-1"}, []string{"dir", "-1"}, 0, false},
		{[]string{"dir", "+3", "-v"}, []string{"dir", "+3"}, 0, true},
		{[]string{"-v", "dir", "-30000"}, []string{"dir", "-30000"}, 0, true},
		{[]string{"-n", "-5", "dir", "-2"}, []string{"dir", "-2"}, -5, false},
		{[]string{"dir", "-n=-5", "-1", "-v"}, []string{"dir", "-1"}, -5, true},
		{[]string{"dir", "--", "-1"}, []string{"dir", "-1"}, 0, false},
	} {
		fs, n, v := mk()
		pos, err := parseN(fs, c.args, 1, 2)
		if err != nil || !slices.Equal(pos, c.pos) || *n != c.n || *v != c.v {
			t.Errorf("%q: pos %q n %d v %v err %v; want %q n %d v %v", c.args, pos, *n, *v, err, c.pos, c.n, c.v)
		}
	}
}

// Verifies: [env-checked-before-replay]
// Fails if: a drift error doesn't say that a variable the run read can
// have another value (when the bundle lists variables set now), or says
// it when none was read, or doesn't label run A as the bundle's.
func TestDriftNamesTheEnvAndLabelsRuns(t *testing.T) {
	e := &DriftError{Text: driftLabels.Replace("    run A at 1ms: x\n    run B at 2ms: y"), Env: []string{"KV_PLANT"}}
	msg := e.Error()
	for _, want := range []string{"an edited program", "a variable the run read (KV_PLANT) that has another value", "run A, the bundle's, at", "run B, this replay, at"} {
		if !strings.Contains(msg, want) {
			t.Errorf("drift text lacks %q:\n%s", want, msg)
		}
	}
	if m := (&DriftError{Text: "x"}).Error(); strings.Contains(m, "variable") {
		t.Errorf("no variables read, yet:\n%s", m)
	}
}

// Verifies: [trace-takes-moments]
// Fails if: trace -kind log (the name moments use) prints nothing where
// -kind user prints the program's lines.
func TestTraceKindLogIsUser(t *testing.T) {
	dir := bundleFor(t, "TestFixtureLedger", ledger)
	get := func(k string) string {
		var out bytes.Buffer
		if code := run([]string{"trace", dir, "-kind", k}, &out, &out); code != 0 {
			t.Fatalf("trace -kind %s: exit %d", k, code)
		}
		return out.String()
	}
	if u, l := get("user"), get("log"); u == "" || u != l {
		t.Errorf("-kind log printed %d bytes, -kind user %d", len(l), len(u))
	}
}
