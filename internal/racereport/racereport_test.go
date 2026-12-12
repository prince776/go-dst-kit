package racereport

import (
	"os"
	"strings"
	"testing"
)

// The recorded reports (testdata/reports.log): real reports this kit's
// race detection made, one per case, and near twins made from them by
// editing a frame or a goroutine's creation, so each rule is pinned both
// ways: a report it decides, and a twin it must leave to a later rule.

const kit = "github.com/prince776/go-dst-kit"

var rules = KitRules()

// recorded is the testdata's reports by case name, as text.
func recorded(t *testing.T) map[string]string {
	t.Helper()
	b, err := os.ReadFile("testdata/reports.log")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	name := ""
	for _, part := range strings.Split(string(b), sep) {
		if c, ok := strings.CutPrefix(strings.TrimSpace(lastLine(part)), "# case: "); ok {
			name = c
			continue
		}
		if strings.Contains(part, header) {
			if name == "" {
				t.Fatalf("a report with no case line before it:\n%s", part)
			}
			out[name] = sep + part + sep
			name = ""
		}
	}
	if len(out) != 13 {
		t.Fatalf("%d recorded cases, want 13", len(out))
	}
	return out
}

func lastLine(s string) string {
	s = strings.TrimRight(s, "\n")
	if i := strings.LastIndexByte(s, '\n'); i >= 0 {
		return s[i+1:]
	}
	return s
}

// one parses text, which must hold exactly one readable report.
func one(t *testing.T, text string) Report {
	t.Helper()
	reps := Parse(text)
	if len(reps) != 1 {
		t.Fatalf("%d reports, want 1:\n%s", len(reps), text)
	}
	if reps[0].Err != nil {
		t.Fatalf("unreadable: %v\n%s", reps[0].Err, text)
	}
	return reps[0]
}

// edit replaces old with new in text, which must hold old.
func edit(t *testing.T, text, old, new string) string {
	t.Helper()
	if !strings.Contains(text, old) {
		t.Fatalf("the twin's edit: %q not in\n%s", old, text)
	}
	return strings.ReplaceAll(text, old, new)
}

// editIn replaces old with new only in the section of text that starts at
// the line beginning with from (an access's line, a goroutine's).
func editIn(t *testing.T, text, from, old, new string) string {
	t.Helper()
	i := strings.Index(text, from)
	if i < 0 {
		t.Fatalf("no %q in\n%s", from, text)
	}
	end := strings.Index(text[i:], "\n\n")
	if end < 0 {
		end = len(text) - i
	}
	sec := text[i : i+end]
	if !strings.Contains(sec, old) {
		t.Fatalf("the twin's edit: %q not in the section %q:\n%s", old, from, sec)
	}
	return text[:i] + strings.Replace(sec, old, new, 1) + text[i+end:]
}

type want struct {
	keep  bool
	rule  int
	class Class
}

func check(t *testing.T, label string, r Report, w want) Verdict {
	t.Helper()
	v := rules.Classify(r)
	if v.Keep != w.keep || v.Rule != w.rule || v.Class != w.class {
		t.Errorf("%s: keep=%v rule %d %s (%s), want keep=%v rule %d %s\nsides: %+v", label, v.Keep, v.Rule, v.Class, v.Why, w.keep, w.rule, w.class, v.Sides)
	}
	return v
}

// Verifies: [race-filter-keeps]
// Fails if: a real report race detection recorded (13 cases: the
// program's pair, two test files', device pairs over the built-in disk
// and a user's, a device's read of the program's buffer, an Always check
// on the loop, two runs' loops, a device timer against the program, two
// device timers' callbacks) gets another verdict than its rule's; or the
// kit's rules don't name this module.
func TestRecordedVerdicts(t *testing.T) {
	if rules.Kit != kit {
		t.Errorf("KitRules().Kit = %q, want %q", rules.Kit, kit)
	}
	rec := recorded(t)
	for name, w := range map[string]want{
		"program-pair":                    {true, 5, Program},
		"harness-pair":                    {false, 4, Harness},
		"device-pair-builtin":             {false, 1, DevicePair},
		"device-pair-user":                {false, 1, DevicePair},
		"device-pair-kit-helper":          {false, 1, DevicePair},
		"device-pair-kit-call":            {false, 1, DevicePair},
		"device-reads-program-buffer":     {true, 5, Program},
		"loop-check-vs-harness":           {false, 4, KitGoroutine},
		"loop-check-reads-program":        {false, 4, KitGoroutine},
		"two-runs-loops":                  {true, 2, TwoRuns},
		"device-timer-vs-program-builtin": {true, 5, Program},
		"device-timer-vs-program-user":    {true, 5, Program},
		"device-timer-callbacks":          {false, 1, DevicePair},
	} {
		check(t, name, one(t, rec[name]), w)
	}
}

// Verifies: [race-filter-device-pair]
// Fails if: a report whose two accesses are both device code is kept or
// dropped by another rule (a device's own state, a kit helper the device
// called above the marker, a call the kit made, the program's callback
// run in two device timers' goroutines), or its near twin, one side's
// marker the program's (devmark.Prog), is still dropped by rule 1.
func TestRuleDevicePair(t *testing.T) {
	rec := recorded(t)
	for _, name := range []string{"device-pair-builtin", "device-pair-user", "device-pair-kit-helper", "device-pair-kit-call", "device-timer-callbacks"} {
		check(t, name, one(t, rec[name]), want{false, 1, DevicePair})
	}
	// The twin: the previous access's marker is the program's callback.
	twin := editIn(t, rec["device-pair-builtin"], "Previous write", kit+"/internal/devmark.Call()", kit+"/internal/devmark.Prog()")
	v := rules.Classify(one(t, twin))
	if v.Rule == 1 || v.Sides[1].Device {
		t.Errorf("a device call against the program called back inside one: %+v", v)
	}
	// The kit helper above the marker doesn't name the device side.
	v = rules.Classify(one(t, rec["device-pair-kit-helper"]))
	for k, s := range v.Sides {
		if !strings.HasPrefix(s.Top.Func, kit+"/device/simdisk.") {
			t.Errorf("side %d named %s, want the device's own frame (simdisk)", k, s.Top.Short())
		}
	}
}

// Verifies: [race-filter-two-runs]
// Fails if: two runs' loops racing (two goroutines the scheduler's Run
// made) are not kept by rule 2; or its twins are: the same goroutine
// number on both sides, or one side's goroutine made by a task's spawn
// (then the other, the loop, is the scheduler's goroutine: rule 4).
func TestRuleTwoRuns(t *testing.T) {
	rec := recorded(t)
	base := rec["two-runs-loops"]
	r := one(t, base)
	check(t, "two-runs-loops", r, want{true, 2, TwoRuns})
	// Twin 1: one goroutine. Both accesses by goroutine of access 0.
	same := r
	same.Accesses[1].Goroutine = r.Accesses[0].Goroutine
	if v := rules.Classify(same); v.Rule == 2 {
		t.Errorf("one loop's two accesses kept as two runs': %+v", v)
	}
	// Twin 2: the previous access's goroutine made by a task's spawn.
	g := r.Accesses[1].Goroutine
	twin := one(t, base)
	gg := twin.Goroutines[g]
	gg.Created = append([]Frame{{Func: kit + "/internal/sched.(*Scheduler).spawn", File: "/src/go-dst-kit/internal/sched/sched.go", Line: 1298}}, gg.Created[1:]...)
	twin.Goroutines[g] = gg
	check(t, "two-runs twin (one side a task)", twin, want{false, 4, KitGoroutine})
}

// Verifies: [race-filter-beside]
// Fails if: a report with exactly one access on a goroutine beside the
// baton (made by the scheduler's loop, or by the sampler's registration)
// and the other on one under it isn't kept by rule 3; or its twins are
// (both beside: left to rule 4's kit goroutine).
func TestRuleBeside(t *testing.T) {
	rec := recorded(t)
	// The loop's check against the harness, its loop goroutine made into
	// the stall watcher (created by the loop) or the sampler.
	base := rec["loop-check-vs-harness"]
	r := one(t, base)
	loopG := r.Accesses[0].Goroutine
	for _, maker := range []string{kit + "/internal/sched.(*Scheduler).loop", kit + "/internal/sched.samplerRegister"} {
		x := one(t, base)
		g := x.Goroutines[loopG]
		g.Created = append([]Frame{{Func: maker, File: "/src/go-dst-kit/internal/sched/x.go", Line: 1}}, g.Created...)
		x.Goroutines[loopG] = g
		check(t, "beside: "+maker, x, want{true, 3, Beside})
		// Twin: both goroutines beside the baton.
		other := x.Accesses[1].Goroutine
		h := x.Goroutines[other]
		h.Created = append([]Frame{{Func: maker, File: "/src/go-dst-kit/internal/sched/x.go", Line: 1}}, h.Created...)
		x.Goroutines[other] = h
		check(t, "both beside: "+maker, x, want{false, 4, KitGoroutine})
	}
	// Neither: the recorded report (the loop is not beside the baton).
	check(t, "loop vs task", r, want{false, 4, KitGoroutine})
}

// Verifies: [race-filter-kit]
// Fails if: rule 4 keeps a report with a non-device access on the
// scheduler's goroutine (an Always check on the loop, even one reading
// the program's state through the program's own function) or whose first
// frame outside the standard library is the kit's, or two test-file
// accesses; or drops its near twins: the loop's access made on a task
// instead (kept), the kit's frame a program's (kept), one test-file
// access in a program's file (kept); or a device-code access with the
// kit's frames above its marker, or on a goroutine the scheduler made (a
// device timer's), makes it drop.
func TestRuleKit(t *testing.T) {
	rec := recorded(t)
	// Kit goroutine.
	base := rec["loop-check-reads-program"]
	r := check(t, "loop-check-reads-program", one(t, base), want{false, 4, KitGoroutine})
	if r.Sides[0].Owner != "program" {
		t.Errorf("the check's access is the program's function (raceprog.Read), owner %q", r.Sides[0].Owner)
	}
	twin := editIn(t, base, "Goroutine ", kit+"/internal/sched.(*Scheduler).Run()", kit+"/internal/sched.(*Scheduler).spawn()")
	check(t, "loop-check twin (on a task)", one(t, twin), want{true, 5, Program})
	// Kit code: the program pair with one access's frame the kit's.
	pp := rec["program-pair"]
	kitTwin := editIn(t, pp, "Read at", kit+"/internal/racecorpus/raceprog.Bump()", kit+"/dst.(*Chan[go.shape.int]).Send()")
	check(t, "kit frame", one(t, kitTwin), want{false, 4, KitCode})
	check(t, "program-pair (the kit-frame twin)", one(t, pp), want{true, 5, Program})
	// A test file of the kit's package is the program's, not the kit's.
	testFile := editIn(t, kitTwin, "Read at", "/src/go-dst-kit/internal/racecorpus/raceprog/raceprog.go", "/src/go-dst-kit/dst/chan_test.go")
	check(t, "kit package, test file", one(t, testFile), want{true, 5, Program})
	// Harness: both test files; the twin with one access in a program file.
	hp := rec["harness-pair"]
	check(t, "harness-pair", one(t, hp), want{false, 4, Harness})
	hTwin := editIn(t, hp, "Read at", kit+"/dsttest.TestWorkload.scenario.func2.4.4()\n      /src/go-dst-kit/dsttest/workload_test.go", "example.com/app.work()\n      /src/app/work.go")
	check(t, "harness twin (one program file)", one(t, hTwin), want{true, 5, Program})
	// Both in an adopter's test files (decided in build stage 6, B):
	// dropped too. Test code may rely on the simulation running one
	// goroutine at a time; production stand-ins (an FSM, a log store)
	// belong in non-test files to be checked (measured on raft's harness:
	// 85 kept reports, 21 pairs, all harness code relying on it).
	adopter := edit(t, edit(t, hp, kit+"/dsttest.TestWorkload", "example.com/app.TestFSM"), "/src/go-dst-kit/dsttest/workload_test.go", "/src/app/fsm_test.go")
	check(t, "adopter's test files", one(t, adopter), want{false, 4, Harness})
	// A device timer's access, on the fire goroutine the scheduler made,
	// against the program's: the kit goroutine is not rule 4's for a
	// device-code access.
	for _, name := range []string{"device-timer-vs-program-builtin", "device-timer-vs-program-user"} {
		check(t, name, one(t, rec[name]), want{true, 5, Program})
	}
	// A device-code access whose top frames are the kit's: not rule 4.
	dev := rec["device-reads-program-buffer"]
	kitAbove := edit(t, dev, kit+"/device/simdisk.(*file).writeAt()", kit+"/internal/devenv.(*Env).Happens()")
	check(t, "device code with the kit's frames above its marker", one(t, kitAbove), want{true, 5, Program})
}

// Verifies: [race-filter-keeps]
// Fails if: a report no rule drops isn't kept by rule 5; its device side
// isn't placed at the program's call (the first frame below the marker
// that is neither the kit's nor std's) and named by the device's own
// frame; a buffer hand-off isn't placed at the program's call; or an
// unreadable report is dropped.
func TestRuleKeeps(t *testing.T) {
	rec := recorded(t)
	v := check(t, "device-reads-program-buffer", one(t, rec["device-reads-program-buffer"]), want{true, 5, Program})
	dev, prog := v.Sides[0], v.Sides[1]
	if !dev.Device || dev.Top.Func != kit+"/device/simdisk.(*file).writeAt" || !strings.HasSuffix(dev.Call.File, "workload_test.go") || dev.Call.Line != 48 {
		t.Errorf("the device side: %+v, want simdisk's writeAt called from workload_test.go:48", dev)
	}
	if prog.Device || !strings.HasSuffix(prog.Top.File, "workload_test.go") {
		t.Errorf("the program side: %+v", prog)
	}
	for _, name := range []string{"device-timer-vs-program-builtin", "device-timer-vs-program-user"} {
		v := check(t, name, one(t, rec[name]), want{true, 5, Program})
		var d Side
		for _, s := range v.Sides {
			if s.Device {
				d = s
			}
		}
		if d.Top.Func != kit+"/internal/racecorpus/racedev.(*scrubFile).MmapRead.func1" || d.Call.Func != "" {
			t.Errorf("%s: the device timer's side %+v, want the scrub callback with no program call", name, d)
		}
	}
	// A hand-off: the World layer's range annotation on the caller.
	handoff := `==================
WARNING: DATA RACE
Read at 0x00c000010000 by goroutine 7:
  runtime.racereadrange()
      <autogenerated>:1 +0x18
  ` + kit + `/dst.raceWriteDone()
      /src/go-dst-kit/dst/trackrace_race.go:20 +0x40
  ` + kit + `/dst.(*trackFile).Write()
      /src/go-dst-kit/dst/trackfs.go:100 +0x80
  example.com/app.(*Log).Append()
      /src/app/log.go:42 +0x60

Previous write at 0x00c000010000 by goroutine 8:
  example.com/app.(*Log).fill()
      /src/app/log.go:30 +0x30

Goroutine 7 (running) created at:
  ` + kit + `/internal/sched.(*Scheduler).spawn()
      /src/go-dst-kit/internal/sched/sched.go:1298 +0x45c

Goroutine 8 (finished) created at:
  ` + kit + `/internal/sched.(*Scheduler).spawn()
      /src/go-dst-kit/internal/sched/sched.go:1298 +0x45c
==================
`
	v = check(t, "hand-off", one(t, handoff), want{true, 5, Program})
	if v.Sides[0].Top.Func != "example.com/app.(*Log).Append" || v.Sides[0].Owner != "program" {
		t.Errorf("a hand-off placed at %+v, want the program's call app.(*Log).Append", v.Sides[0])
	}
	// Unreadable: a report with one access.
	bad := sep + header + "\nRead at 0x00c000010000 by goroutine 7:\n  example.com/app.f()\n      /src/app/a.go:1 +0x1\n" + sep
	rs := Parse(bad)
	if len(rs) != 1 || rs[0].Err == nil {
		t.Fatalf("a one-access report parsed: %+v", rs)
	}
	if v := rules.Classify(rs[0]); !v.Keep || v.Class != Unreadable {
		t.Errorf("an unreadable report: %+v, want kept", v)
	}
}

// lose replaces the stack of the access whose line starts with from by
// the race detector's lost-stack line.
func lose(t *testing.T, text, from string) string {
	t.Helper()
	i := strings.Index(text, from)
	if i < 0 {
		t.Fatalf("no %q", from)
	}
	nl := strings.IndexByte(text[i:], '\n') + i + 1
	end := strings.Index(text[nl:], "\n\n") + nl
	return text[:nl] + "  " + lostLine + "\n" + text[end:]
}

// Verifies: [race-filter-lost-stack]
// Fails if: a report with a lost stack is dropped when its restored
// access alone doesn't decide it (a device-code access, a program's), or
// kept without Lost; or one whose restored access is on the scheduler's
// goroutine (rule 4 on that access alone) is kept.
func TestLostStack(t *testing.T) {
	rec := recorded(t)
	for _, c := range []struct {
		name string
		want want
	}{
		{"device-pair-builtin", want{true, 5, Program}},
		{"program-pair", want{true, 5, Program}},
		{"loop-check-reads-program", want{false, 4, KitGoroutine}},
	} {
		text := lose(t, rec[c.name], "Previous ")
		r := one(t, text)
		if !r.Accesses[1].Lost || len(r.Accesses[1].Frames) != 0 {
			t.Fatalf("%s: the previous access isn't lost: %+v", c.name, r.Accesses[1])
		}
		v := check(t, c.name+" (lost)", r, c.want)
		if !v.Lost {
			t.Errorf("%s: Lost not set", c.name)
		}
	}
}

// Verifies: [race-filter-generic]
// Fails if: a recorded report's verdict (keep, rule, class, which side is
// device code, the device side's call site) changes when its devices'
// frames are another module's package (a user's device) instead of the
// built-in disk's or the kit module's user-style blobfs.
func TestGenericVerdicts(t *testing.T) {
	rec := recorded(t)
	renames := []struct{ from, to string }{
		{kit + "/device/simdisk.", "example.com/mydisk."},
		{"/src/go-dst-kit/device/simdisk/simdisk.go", "/src/mydisk/mydisk.go"},
		{kit + "/internal/racecorpus/userdev/blobfs.", "example.com/blob."},
		{"/src/go-dst-kit/internal/racecorpus/userdev/blobfs/blobfs.go", "/src/blob/blob.go"},
		{kit + "/internal/racecorpus/racedev.", "example.com/scrub."},
		{"/src/go-dst-kit/internal/racecorpus/racedev/timers.go", "/src/scrub/timers.go"},
	}
	n := 0
	for name, text := range rec {
		other := text
		for _, r := range renames {
			other = strings.ReplaceAll(other, r.from, r.to)
		}
		if other == text {
			continue
		}
		n++
		a, b := rules.Classify(one(t, text)), rules.Classify(one(t, other))
		if a.Keep != b.Keep || a.Rule != b.Rule || a.Class != b.Class || a.Lost != b.Lost {
			t.Errorf("%s: %v %d %s with the kit module's devices, %v %d %s with a user's", name, a.Keep, a.Rule, a.Class, b.Keep, b.Rule, b.Class)
		}
		for k := range a.Sides {
			if a.Sides[k].Device != b.Sides[k].Device || a.Sides[k].Call != b.Sides[k].Call {
				t.Errorf("%s side %d: %+v with the kit module's devices, %+v with a user's", name, k, a.Sides[k], b.Sides[k])
			}
		}
	}
	if n < 8 {
		t.Errorf("only %d recorded reports have device frames to rename", n)
	}
	// A device call against the program called back from inside one
	// (devmark.Prog): the called-back side is the program's, whatever
	// package its frames are in.
	prog := editIn(t, rec["device-reads-program-buffer"], header, kit+"/internal/devmark.Call()", kit+"/internal/devmark.Prog()")
	if v := rules.Classify(one(t, prog)); v.Sides[0].Device || !strings.HasPrefix(v.Sides[0].Top.Func, kit+"/device/simdisk.") {
		t.Fatalf("the called-back twin's first access: %+v, want the program's, its top frame the built-in disk's", v.Sides[0])
	}
	user := prog
	for _, r := range renames {
		user = strings.ReplaceAll(user, r.from, r.to)
	}
	if a, b := rules.Classify(one(t, prog)), rules.Classify(one(t, user)); a.Keep != b.Keep || a.Rule != b.Rule || a.Class != b.Class || a.Sides[0].Owner != b.Sides[0].Owner {
		t.Errorf("the program called back from a device call: %v %d %s (%s) over the built-in disk, %v %d %s (%s) over a user's", a.Keep, a.Rule, a.Class, a.Sides[0].Owner, b.Keep, b.Rule, b.Class, b.Sides[0].Owner)
	}
	// And the two recorded pairs of the same program over the built-in
	// disk and a user's (blobfs) agree as they were recorded.
	for _, p := range [][2]string{{"device-pair-builtin", "device-pair-user"}, {"device-timer-vs-program-builtin", "device-timer-vs-program-user"}} {
		a, b := rules.Classify(one(t, rec[p[0]])), rules.Classify(one(t, rec[p[1]]))
		if a.Keep != b.Keep || a.Rule != b.Rule || a.Class != b.Class {
			t.Errorf("%s vs %s: %+v vs %+v", p[0], p[1], a, b)
		}
	}
}

// Verifies: [race-report-parses]
// Fails if: a recorded report isn't read field by field: an access's
// operation, address, goroutine and frames (function, file, line); a
// goroutine's state and creation stack; the main goroutine; a lost stack.
func TestParseRecorded(t *testing.T) {
	rec := recorded(t)
	r := one(t, rec["program-pair"])
	a0, a1 := r.Accesses[0], r.Accesses[1]
	if a0.Op != "Read" || a1.Op != "Previous write" || a0.Write() || !a1.Write() || a0.Addr != "0x00c000096000" || a0.Goroutine != 16 || a1.Goroutine != 15 {
		t.Errorf("accesses: %+v / %+v", a0, a1)
	}
	if f := a0.Frames[0]; f.Func != kit+"/internal/racecorpus/raceprog.Bump" || f.File != "/src/go-dst-kit/internal/racecorpus/raceprog/raceprog.go" || f.Line != 18 || f.Pkg() != kit+"/internal/racecorpus/raceprog" {
		t.Errorf("top frame: %+v", f)
	}
	if g := r.Goroutines[15]; g.State != "finished" || g.Created[0].Func != kit+"/internal/sched.(*Scheduler).spawn" || g.Created[0].Line != 1298 {
		t.Errorf("goroutine 15: %+v", g)
	}
	if g := r.Goroutines[16]; g.State != "running" {
		t.Errorf("goroutine 16: %+v", g)
	}
	// The main goroutine, and a lost stack.
	text := strings.Replace(rec["program-pair"], "Previous write at 0x00c000096000 by goroutine 15:", "Previous write at 0x00c000096000 by main goroutine:", 1)
	text = lose(t, text, "Previous ")
	r = one(t, text)
	if !r.Accesses[1].Main || !r.Accesses[1].Lost {
		t.Errorf("main goroutine, lost: %+v", r.Accesses[1])
	}
	// Package paths: type arguments, closures.
	for fn, want := range map[string]string{
		kit + "/internal/sched.(*Chan[go.shape.*uint8]).Recv":  kit + "/internal/sched",
		kit + "/internal/sched.(*Chan[github.com/a/b.T]).Send": kit + "/internal/sched",
		kit + "/dsttest.TestWorkload.scenario.func2.4.1":       kit + "/dsttest",
		"runtime.mapaccess2_fast64":                            "runtime",
		"github.com/hashicorp/raft.(*Raft).runFollower":        "github.com/hashicorp/raft",
		"math/rand/v2.(*PCG).next":                             "math/rand/v2",
	} {
		if got := (Frame{Func: fn}).Pkg(); got != want {
			t.Errorf("Pkg(%q) = %q, want %q", fn, got, want)
		}
	}
	// Std: a dotless module's absolute files are not the standard library's.
	if !(Frame{Func: "sync.(*Mutex).Lock", File: "sync/mutex.go"}).Std() || (Frame{Func: "myapp.f", File: "/home/u/myapp/a.go"}).Std() || (Frame{Func: kit + "/dst.f", File: "dst/a.go"}).Std() {
		t.Errorf("Std is wrong")
	}
}
