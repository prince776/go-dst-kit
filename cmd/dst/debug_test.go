package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/internal/bundle"
	"github.com/prince776/go-dst-kit/internal/moment"
)

// fakeDlv writes a dlv that records what it is started with (its
// arguments one to a line, its directory, the init file and the script it
// was given) in a transcript file and exits; it answers "version" as
// version.
func fakeDlv(t *testing.T, version string) (dlv, transcript string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("a shell script")
	}
	dir := t.TempDir()
	transcript = filepath.Join(dir, "transcript")
	dlv = filepath.Join(dir, "dlv")
	script := `#!/bin/sh
if [ "$1" = version ]; then
  printf 'Delve Debugger\nVersion: ` + version + `\nBuild: $Id: fake $\n'
  exit 0
fi
{
  echo "cwd $PWD"
  echo "term ${TERM-unset}"
  for a in "$@"; do echo "arg $a"; done
  while [ $# -gt 0 ]; do
    if [ "$1" = --init ]; then echo "--- init"; cat "$2"; echo "--- script"; sed -n "s/^source //p" "$2" | while read f; do cat "$f"; done; fi
    shift
  done
} > '` + transcript + `'
`
	if err := os.WriteFile(dlv, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return dlv, transcript
}

// Verifies: [debug-starts-delve]
// Verifies: [debug-no-colours-off-terminal]
// Fails if: dst debug DIR [MOMENT], with a Delve that records its start,
// doesn't start it as `dlv exec <debug binary> --init <init file> --
// <replay arguments> -dst.momentsfrom=DIR -dst.breakat=MOMENT` in the
// test's package directory, with the moment given as an argument or by
// -at (a step number too: the old form), the binary built without
// optimisation and kept; if the init file doesn't load the kit's script
// and continue; if the script's `goto` doesn't restart with the base
// arguments, -dst.breakat=<the moment> and -dst.from=<the current step>,
// and re-enable the breakpoints of the user; if -print isn't the old dlv
// test line; if -script doesn't print the init file's path, -vscode a
// launch.json entry that has the arguments and the binary; if Delve is started
// without TERM=dumb though the output is a buffer; if a moment
// that names nothing starts Delve; or if a missing or an older Delve
// isn't refused with how to install it. (The commands themselves run in
// Delve: [debug-session-real-delve].)
func TestDebugStartsDelve(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a test binary")
	}
	dir := bundleFor(t, "TestFixtureCounter", counter)
	t.Setenv("DST_FIXTURE", "1")
	b, err := bundle.Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	abs, _ := filepath.Abs(dir)
	dlv, transcript := fakeDlv(t, "1.27.2")
	t.Setenv("DST_DLV", dlv)
	debug := func(args ...string) (string, string, int) {
		var out, errw bytes.Buffer
		code := run(append([]string{"debug"}, append(args, "-dir", ".")...), &out, &errw)
		return out.String(), errw.String(), code
	}

	for _, c := range []struct {
		args   []string
		breakA string
	}{
		{[]string{dir}, "-dst.breakat=fail"},
		{[]string{dir, "fail -3"}, "-dst.breakat=fail -3"},
		{[]string{dir, "-at", "12"}, "-dst.breakat=12"},
		{[]string{dir, "t=100ms"}, "-dst.breakat=t=100ms"},
	} {
		os.Remove(transcript)
		_, msg, code := debug(c.args...)
		if code != 0 {
			t.Fatalf("dst debug %q: exit %d: %s", c.args, code, msg)
		}
		data, err := os.ReadFile(transcript)
		if err != nil {
			t.Fatalf("dst debug %q: the Delve wasn't started: %v\n%s", c.args, err, msg)
		}
		tr := string(data)
		// The output here is a buffer, not a terminal: Delve's colours are
		// off (it keeps them unless TERM is dumb).
		if !strings.Contains(tr, "term dumb\n") {
			t.Errorf("dst debug %q: Delve started with colours on though the output isn't a terminal:\n%s", c.args, tr)
		}
		for _, want := range []string{"arg exec\n", "arg --init\n", "arg --\n", "arg -test.run\n", "arg ^TestFixtureCounter$\n", "arg -dst.momentsfrom=" + abs + "\n", "arg " + c.breakA + "\n", ".debug.test\n"} {
			if !strings.Contains(tr, want) {
				t.Errorf("dst debug %q: the transcript lacks %q:\n%s", c.args, want, tr)
			}
		}
		if m := regexp.MustCompile(`(?m)^cwd (.*)$`).FindStringSubmatch(tr); m == nil || !strings.HasSuffix(m[1], "cmd/dst") {
			t.Errorf("dst debug %q: started in %v, want the test's package directory (cmd/dst)", c.args, m)
		}
		bin := regexp.MustCompile(`(?m)^arg (\S+\.debug\.test)$`).FindStringSubmatch(tr)
		if bin == nil {
			t.Fatalf("no debug binary in\n%s", tr)
		}
		if _, err := os.Stat(bin[1]); err != nil {
			t.Errorf("the debug binary isn't kept: %v", err)
		}
	}

	// What the init file and the script do.
	data, _ := os.ReadFile(transcript)
	tr := string(data)
	init, script, _ := strings.Cut(tr[strings.Index(tr, "--- init"):], "--- script")
	if !strings.Contains(init, "source ") || !strings.Contains(init, "\nkitstart\n") {
		t.Errorf("the init file doesn't load the script and run to the moment (kitstart):\n%s", init)
	}
	for _, want := range []string{
		`DST_BASE = ["-test.run", "^TestFixtureCounter$"`, `"-dst.momentsfrom=` + abs + `"`,
		`def command_where(`, `def command_goto(`, `def command_watches(`,
		`restart(ResetArgs = True, NewArgs = DST_BASE + ["-dst.breakat=" + m] + cur)`,
		`cur = ["-dst.from=" + _str("Step")]`,
		`toggle_breakpoint(Id = b.ID)`,
	} {
		if !strings.Contains(script, want) {
			t.Errorf("the script lacks %q", want)
		}
	}
	if strings.Count(script, "toggle_breakpoint(") != 3 { // _replay turns them off; goto and the step-end replay turn them on
		t.Errorf("goto must turn the user's breakpoints off for the replay and on at the moment: %d toggles", strings.Count(script, "toggle_breakpoint("))
	}

	// The old form and -print are what they were.
	out, _, code := debug(dir, "-at", "12", "-print")
	if want := debugCommand(b.Manifest, 12) + "\n"; code != 0 || out != want {
		t.Errorf("-print: %q (exit %d), want %q", out, code, want)
	}
	out, _, _ = debug(dir, "-print")
	if want := debugCommand(b.Manifest, b.Manifest.Failure.Step) + "\n"; out != want {
		t.Errorf("-print with no step: %q, want %q", out, want)
	}
	// -script, -vscode start nothing.
	os.Remove(transcript)
	out, _, code = debug(dir, "-script")
	if p := strings.TrimSpace(out); code != 0 || !strings.HasSuffix(p, "debug.init") || !fileExists(p) {
		t.Errorf("-script printed %q (exit %d)", out, code)
	}
	out, _, code = debug(dir, "fail -2", "-vscode")
	var lj struct {
		Configurations []struct {
			Mode, Program, Request string
			Args                   []string
		}
	}
	if err := json.Unmarshal([]byte(out), &lj); err != nil || code != 0 || len(lj.Configurations) != 1 {
		t.Fatalf("-vscode: %v, exit %d\n%s", err, code, out)
	}
	if c := lj.Configurations[0]; c.Mode != "exec" || c.Request != "launch" || !strings.HasSuffix(c.Program, ".debug.test") || !fileExists(c.Program) ||
		!strings.Contains(strings.Join(c.Args, " "), "-dst.breakat=fail -2") || !strings.Contains(strings.Join(c.Args, " "), "-dst.momentsfrom="+abs) {
		t.Errorf("-vscode's configuration: %+v", c)
	}
	if fileExists(transcript) {
		t.Errorf("-script or -vscode started Delve")
	}
	// A moment that names nothing starts nothing.
	if _, msg, code := debug(dir, "fault 9"); code == 0 || !strings.Contains(msg, "no fault event 9") || fileExists(transcript) {
		t.Errorf("an unresolvable moment: exit %d, %q, delve started: %v", code, msg, fileExists(transcript))
	}
	// Delve too old, or missing.
	old, _ := fakeDlv(t, "1.20.1")
	t.Setenv("DST_DLV", old)
	if _, msg, code := debug(dir); code == 0 || !strings.Contains(msg, "older than "+minDelve) || !strings.Contains(msg, "go install github.com/go-delve/delve/cmd/dlv@latest") {
		t.Errorf("an old Delve: exit %d: %s", code, msg)
	}
	t.Setenv("DST_DLV", "")
	// Only Delve goes from the PATH: under -race, go needs the C compiler.
	var path []string
	for _, d := range filepath.SplitList(os.Getenv("PATH")) {
		if !fileExists(filepath.Join(d, "dlv")) {
			path = append(path, d)
		}
	}
	t.Setenv("PATH", strings.Join(path, string(filepath.ListSeparator)))
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("no go on the PATH but beside a dlv")
	}
	t.Setenv("GOPATH", t.TempDir())
	t.Setenv("GOBIN", "")
	if _, msg, code := debug(dir); code == 0 || !strings.Contains(msg, "go install github.com/go-delve/delve/cmd/dlv@latest") {
		t.Errorf("no Delve: exit %d: %s", code, msg)
	}
}

// Verifies: [debug-delve-version]
// Fails if a Delve older than the minimum passes the check, or one at or
// above it (any patch, minor or major above), or output with no version, doesn't
// behave: only an older one is refused, with how to update it.
func TestCheckDelve(t *testing.T) {
	for _, c := range []struct {
		out string
		ok  bool
	}{
		{"Delve Debugger\nVersion: " + minDelve + "\n", true},
		{"Version: 1.27.3", true},
		{"Version: 1.28.0", true},
		{"Version: 2.0.0", true},
		{"Version: 1.27.1", false},
		{"Version: 1.26.9", false},
		{"Version: 0.99.0", false},
		{"nothing", false},
	} {
		if err := checkDelve(c.out); (err == nil) != c.ok {
			t.Errorf("%q: %v, want ok=%v", c.out, err, c.ok)
		}
	}
}

// Verifies: [debug-session-real-delve]
// Fails if, in a session with a real Delve (skipped without one), driven by
// commands on its standard input with a timeout, the debugger isn't
// stopped at the failing step when it starts; `goto` doesn't land on the
// step dst explain resolves for the moment (fail -3, a step number, a
// time, a goroutine's earlier step); `where` names another step than the
// scheduler's; a breakpoint of the user's is lost by a goto or hit on the
// replay's way to the moment; `watches` doesn't show the watch's value; or a
// moment that doesn't resolve moves the session instead of leaving it where it was
// with the resolver's error; a stop isn't in the program's frame (next needs
// no into, into stays a no-op), or the program's n there isn't the watch's
// value at the trap, or the scheduler isn't at the trap's step.
func TestDebugSessionRealDelve(t *testing.T) {
	if testing.Short() {
		t.Skip("runs Delve on a test binary")
	}
	if _, err := findDelve(); err != nil {
		t.Skipf("no usable Delve: %v", err)
	}
	dir := bundleFor(t, "TestFixtureCounter", counter)
	t.Setenv("DST_FIXTURE", "1")
	b, err := bundle.Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	fail := b.Manifest.Failure.Step
	step := func(m string) uint64 {
		t.Helper()
		r, err := moment.Resolve(b, m, 0)
		if err != nil {
			t.Fatal(err)
		}
		return r.Step
	}
	cmds := strings.Join([]string{
		"where",
		"goto fail -3", "where",
		"break " + lineOf(t, "n++"), // the counter's increment, in the fixture
		"goto 7", "where", "next", "where", "into",
		"goto t=100ms", "where",
		`goto log "no such line"`, "where",
		"print n", "print dsttest.debugSched.steps", // the program's own state, live, in its frame
		"watches",
		"continue", "where", // the user's breakpoint
		"exit", "",
	}, "\n")
	r, w, _ := os.Pipe()
	w.WriteString(cmds)
	w.Close()
	prevIn, prevTO := os.Stdin, debugTimeout
	os.Stdin, debugTimeout = r, 3*time.Minute
	defer func() { os.Stdin, debugTimeout = prevIn, prevTO }()
	var out, errw bytes.Buffer
	if code := run([]string{"debug", dir, "-dir", "."}, &out, &errw); code != 0 {
		t.Fatalf("dst debug: exit %d\n%s\n%s", code, errw.String(), tail(out.String()))
	}
	text := regexp.MustCompile("\x1b\\[[0-9;]*m").ReplaceAllString(out.String(), "")
	var steps []uint64
	for _, m := range regexp.MustCompile(`(?m)^(?:\(dlv\) )?step (\d+), `).FindAllStringSubmatch(text, -1) {
		var n uint64
		for _, c := range m[1] {
			n = n*10 + uint64(c-'0')
		}
		steps = append(steps, n)
	}
	// The stop at the start (init's where), the typed where, then each goto's and where's.
	t100 := step("t=100ms")
	want := []uint64{fail, fail, fail - 3, fail - 3, 7, 7, 7, t100, t100, t100, t100}
	if len(steps) < len(want) || !slices.Equal(steps[:len(want)], want) {
		t.Fatalf("steps the session reported: %v, want it to begin %v\n%s", steps, want, tail(text))
	}
	if !strings.Contains(text, "did not resolve") || !(strings.Contains(text, "the run logged no lines") || strings.Contains(text, "no log line contains")) {
		t.Errorf("an unresolved moment gave no error:\n%s", tail(text))
	}
	if !strings.Contains(text, "n = ") {
		t.Errorf("watches doesn't show the watch's value:\n%s", tail(text))
	}
	if !strings.Contains(text, "stopped in your code") {
		t.Errorf("the user's breakpoint was lost by the gotos, or hit before the moment:\n%s", tail(text))
	}
	// A stop is in the step's code, on the topmost frame, and lists its
	// source, not the kit's trap; `next` goes on from there.
	// (the Sleep returns to the line after it: n++, which has not run).
	sleepAt := lineOf(t, "w.Sleep(pause) // the step")
	var nInc int // counter's n++, the line after its Sleep
	fmt.Sscan(sleepAt[strings.LastIndexByte(sleepAt, ':')+1:], &nInc)
	nInc++
	if !strings.Contains(text, "Frame ") || !strings.Contains(text, fmt.Sprintf("=>  %d:", nInc)) && !strings.Contains(text, fmt.Sprintf("=> %d:", nInc)) {
		t.Errorf("a stop doesn't list the step's code:\n%s", tail(text))
	}
	// [debug-stop-is-in-the-program-frame]: no `into` before `next` (the
	// session above goes to `next` right after a stop, and it moved), `into`
	// is a no-op, and the program's state at the stop is the trap's: its n
	// now is the watch's value the trap recorded, and the scheduler is at
	// the trap's step.
	if !strings.Contains(text, "you are in your code already") {
		t.Errorf("`into` after a stop in your code isn't a no-op alias:\n%s", tail(text))
	}
	live := regexp.MustCompile(`(?m)^\(dlv\) (\d+)\r?$`).FindAllStringSubmatch(text, -1)
	trapN := regexp.MustCompile(`(?m)^\s+n = (\d+)`).FindStringSubmatch(text)
	if len(live) < 2 || trapN == nil || live[len(live)-2][1] != trapN[1] || trapN[1] == "0" {
		t.Errorf("the program's n in its frame (%v) isn't the watch's value at the trap (%v), or is 0 (a check that can't tell):\n%s", live, trapN, tail(text))
	} else if live[len(live)-1][1] != fmt.Sprint(t100) {
		t.Errorf("the scheduler's step in the program's frame is %s, want the trap's, %d", live[len(live)-1][1], t100)
	}
	if strings.Contains(text, "not on topmost frame") || strings.Contains(text, "Command failed") && !strings.Contains(text, "did not resolve") {
		t.Errorf("a command failed:\n%s", tail(text))
	}
}

// Verifies: [debug-session-step-is-true]
// Fails if, in a session with a real Delve (skipped without one), after
// `goto N` at a step whose goroutine waits again inside a standard-library
// call (bufio's ReadString on a conn that has bytes but no line yet: the
// step doesn't return to the program's frame), the scheduler's step
// (`print dsttest.debugSched.steps`) isn't N or `where`'s header names
// another step; if that step's stop doesn't say the step doesn't return to
// your code; if no step of the server's goroutine is such a step (against
// vacuity: the fixture must produce one); if `goto` past the run's last step
// moves or ends the session instead of saying "outside the run" and keeping
// the step; or if `where`'s waker for a step differs from dst explain's for
// the same step and goroutine.
func TestDebugStepIsTrue(t *testing.T) {
	if testing.Short() {
		t.Skip("runs Delve on a test binary")
	}
	if _, err := findDelve(); err != nil {
		t.Skipf("no usable Delve: %v", err)
	}
	dir := bundleFor(t, "TestFixtureLines", lines)
	t.Setenv("DST_FIXTURE", "1")
	b, err := bundle.Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	// The server's connection goroutines' steps (not the last: that is the failing step).
	var cands []uint64
	for i, s := range b.Steps {
		if strings.HasPrefix(s.Goroutine, "srv/") && !strings.Contains(s.Goroutine, "main") && uint64(i+1) < b.Manifest.Failure.Step && len(cands) < 12 {
			cands = append(cands, uint64(i+1))
		}
	}
	if len(cands) < 3 {
		t.Fatalf("the fixture's server goroutine took %d steps: %v", len(cands), cands)
	}
	var cmds []string
	for _, n := range cands {
		cmds = append(cmds, fmt.Sprintf("goto %d", n), "print dsttest.debugSched.steps", "where")
	}
	last := uint64(len(b.Steps))
	cmds = append(cmds, fmt.Sprintf("goto %d", last+1000), "where", "print dsttest.debugSched.steps", "exit", "")
	r, w, _ := os.Pipe()
	w.WriteString(strings.Join(cmds, "\n"))
	w.Close()
	prevIn, prevTO := os.Stdin, debugTimeout
	os.Stdin, debugTimeout = r, 5*time.Minute
	defer func() { os.Stdin, debugTimeout = prevIn, prevTO }()
	var out, errw bytes.Buffer
	if code := run([]string{"debug", dir, "-dir", "."}, &out, &errw); code != 0 {
		t.Fatalf("dst debug: exit %d\n%s\n%s", code, errw.String(), tail(out.String()))
	}
	text := regexp.MustCompile("\x1b\\[[0-9;]*m").ReplaceAllString(out.String(), "")
	// Each goto: the scheduler's step, then where's header, both N.
	live := regexp.MustCompile(`(?m)^\(dlv\) (\d+)\r?$`).FindAllStringSubmatch(text, -1)
	hdr := regexp.MustCompile(`(?m)^(?:\(dlv\) )?step (\d+), `).FindAllStringSubmatch(text, -1)
	if len(live) < len(cands)+1 {
		t.Fatalf("%d `print` answers for %d gotos:\n%s", len(live), len(cands), tail(text))
	}
	for i, n := range cands {
		if live[i][1] != fmt.Sprint(n) {
			t.Errorf("after goto %d the scheduler is at step %s", n, live[i][1])
		}
	}
	// where's header after each goto is its step: the headers, in order, after the first two (init's stop, and none typed).
	var got []string
	for _, h := range hdr {
		got = append(got, h[1])
	}
	for _, n := range cands {
		if !slices.Contains(got, fmt.Sprint(n)) {
			t.Errorf("no `where` header names step %d: %v", n, got)
		}
	}
	if strings.Contains(text, "stopped in your code, in step") {
		t.Errorf("a stop says the session is in another step than the kit's:\n%s", tail(text))
	}
	if !strings.Contains(text, "doesn't return to your code before it ends") {
		t.Errorf("no step of the server's goroutine ended inside the standard library's call (the fixture can't tell):\n%s", tail(text))
	}
	if !strings.Contains(text, "is outside the run") {
		t.Errorf("a goto past the run's end wasn't refused as dst explain refuses it:\n%s", tail(text))
	}
	if after := live[len(live)-1][1]; after != fmt.Sprint(cands[len(cands)-1]) {
		t.Errorf("after the refused goto the session is at step %s, want %d", after, cands[len(cands)-1])
	}
	// A6: the session's waker is dst explain's at that step: the first step
	// of the server's goroutine whose waker has a named cause.
	checked := false
	for _, n := range cands {
		x, err := explainAt(b, dir, ".", fmt.Sprint(n), 8, io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		task := b.Steps[n-1].Goroutine
		for _, g := range x.Workers {
			if g.Task == task && g.Waker != nil && g.Waker.Cause != nil {
				checked = true
				if !strings.Contains(text, g.Waker.Text()) {
					t.Errorf("explain's waker %q for %s at step %d isn't in the session's output:\n%s", g.Waker.Text(), task, n, tail(text))
				}
			}
		}
		if checked {
			break
		}
	}
	if !checked {
		t.Errorf("explain names no waker with a cause for the server's goroutine at any step (a check that can't tell)")
	}
}

// Verifies: [debug-print-warns-on-env]
// Fails if: dst debug DIR -print, in an environment other than the failing
// run's (FIXTURE_PLANT was set then, is unset now), prints the line
// without a warning that says so, as the commands that start the run
// refuse; or warns when the environment is the run's (a warning that is
// always printed says nothing); or prints anything else than the line on
// stdout.
func TestDebugPrintWarnsWhenEnvDiffers(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs a test binary")
	}
	t.Setenv("FIXTURE_PLANT", fixtureSecret)
	dir := bundleFor(t, "TestFixturePlanted", planted)
	var warned bytes.Buffer
	defer func(w io.Writer) { warn = w }(warn)
	warn = &warned
	print := func() string {
		warned.Reset()
		var out, errw bytes.Buffer
		if code := run([]string{"debug", dir, "7", "-print"}, &out, &errw); code != 0 {
			t.Fatalf("exit %d: %s", code, errw.String())
		}
		return out.String()
	}
	if got := print(); warned.Len() != 0 || !strings.HasPrefix(got, "FIXTURE_PLANT=\"${FIXTURE_PLANT?}\" dlv test ") {
		t.Errorf("with the environment as it was: warned %q, printed %q", warned.String(), got)
	}
	os.Unsetenv("FIXTURE_PLANT")
	got := print()
	if w := warned.String(); !strings.Contains(w, "warning: the run read FIXTURE_PLANT, which was set when the seed failed and is unset now") {
		t.Errorf("without the variable: warned %q", w)
	}
	if !strings.HasPrefix(got, "FIXTURE_PLANT=\"${FIXTURE_PLANT?}\" dlv test ") || strings.Count(got, "\n") != 1 {
		t.Errorf("the line is not printed as it was: %q", got)
	}
}
