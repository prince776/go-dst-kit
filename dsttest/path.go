package dsttest

import (
	"flag"
	"fmt"
	"os"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/prince776/go-dst-kit/internal/execution"
	"github.com/prince776/go-dst-kit/internal/sched"
)

// Path names a run: a root seed and, optionally, forks. The root seed
// decides the run's configuration (fault mix, features, fault-point
// settings, clocks) and its choices until the first fork; each fork
// reseeds every stream of choices (scheduling, fault timing, host
// randomness, disk, network, fault-point calls) from its own seed.
//
// A path replays exactly against the same code. After the code changes
// it is still a valid run with the same configuration, but may play
// differently: forks anchored to a marker drift less than ones anchored
// to a step.
//
// Its text form, accepted by -dst.path:
//
//	17                          the seed alone
//	17/"leader elected"#2:99    then, just after the 2nd call of the "leader elected" marker, seed 99
//	17/@4821:99                 then, from step 4821, seed 99
//	17/@4821:99!                the same, and a fault injected there (Fork.Strike)
//	17/@4821:99~3,7             the same run without its 3rd and 7th fault events (Drop)
//	17~c2                       the seed without its 2nd call fault (DropCalls)
//	17~3,c2                     both
//	17/@4821="db/apply#12"      the seed, with goroutine db/apply#12 taking step 4821 (Swaps)
//
// A swap's goroutine is quoted as Go quotes a string (names hold "/",
// "#" and spaces); a shell needs the whole path in single quotes, as
// the replay lines the kit prints have it.
type Path struct {
	Seed  uint64
	Forks []Fork
	// Drop leaves fault events out, by number: the injector numbers each
	// fault event it fires during the fault phase (a fault class's turn,
	// whether or not it finds a target, and a strike), from 1, in firing
	// order, and skips the effect of those listed, drawing as it would
	// have, so every other event fires at the same time with the same
	// draws ([fault-event-drop]; the event log shows the numbers:
	// "inject: fault event 3: crash"). dsttest/shrink fills it in.
	// Experimental: may change in a minor release.
	Drop []int
	// DropCalls leaves call faults out, by number: every firing of a
	// per-call fault (a component's Happens answering yes, during the
	// fault phase) is numbered in a sequence of its own, from 1, in
	// firing order (Result.CallLog; the event log shows "inject: call
	// fault 2 at T: NAME on COMPONENT"), apart from Drop's fault events,
	// whose numbers it doesn't change. A dropped one's draw is made, and
	// Happens answers no ([call-fault-drop]).
	// Experimental: may change in a minor release.
	DropCalls []int
	// Swaps each run another goroutine at a step than the one the run
	// picks there, changing nothing else (see Swap). dst why fills it in.
	// Experimental: may change in a minor release.
	Swaps []Swap
}

// Swap is a swap fork: at step Step, the goroutine Goroutine takes the
// step instead of the one the run picks there, and nothing else changes:
// the scheduler's draw for the step is made as it would have been
// ([swap-changes-one-pick]; under PCT, its priorities stay as they
// were). Goroutine is as the timeline and the step list name it
// ("host/name#id", Task.String), which on the same path up to Step
// names one goroutine. A goroutine that can't take the step (not
// runnable there), or a run that ends before Step, fails the run as
// misuse, never a silent no-op ([swap-is-checked]).
// Experimental: may change in a minor release.
type Swap struct {
	Step      uint64 `json:"step"`
	Goroutine string `json:"goroutine"`
}

func (p Path) schedSwaps() []sched.Swap {
	var out []sched.Swap
	for _, w := range p.Swaps {
		out = append(out, sched.Swap{Step: w.Step, Task: w.Goroutine})
	}
	return out
}

// Fork continues a run with fresh randomness from Seed: just after the
// Nth time the marker Marker is reached, or, with no Marker, at
// scheduler step Step.
type Fork struct {
	Marker string `json:"marker,omitempty"`
	N      int    `json:"n,omitempty"`
	Step   uint64 `json:"step,omitempty"`
	Seed   uint64 `json:"seed"`
	// Strike: just after the fork, the runner injects one fault (a crash,
	// a partition, a pause or a server loss, of the classes the seed has
	// on), so the fork tries a fault in the situation it was taken in
	// (Legolas: faults aimed at states). Only within the fault phase.
	// Experimental: may change in a minor release.
	Strike bool `json:"strike,omitempty"`
}

// Then returns p with one more fork.
func (p Path) Then(f Fork) Path {
	q := p.clone()
	q.Forks = append(q.Forks, f)
	return q
}

// clone is p whole, with its own copy of each list: a path built from it
// (a drop added, a fork cut) keeps every part of p, its swaps included,
// and changes nothing of p's. Build a changed path from p.clone() (or a
// copy of p), never from a literal naming p's fields one by one: a field
// left out runs another path ([path-clone-keeps-all]).
func (p Path) clone() Path {
	q := p
	q.Forks, q.Drop, q.DropCalls, q.Swaps = slices.Clone(p.Forks), slices.Clone(p.Drop), slices.Clone(p.DropCalls), slices.Clone(p.Swaps)
	return q
}

func (p Path) String() string {
	var b strings.Builder
	fmt.Fprint(&b, p.Seed)
	for _, f := range p.Forks {
		if f.Marker != "" {
			fmt.Fprintf(&b, "/%s#%d:%d", strconv.Quote(f.Marker), f.N, f.Seed)
		} else {
			fmt.Fprintf(&b, "/@%d:%d", f.Step, f.Seed)
		}
		if f.Strike {
			b.WriteByte('!')
		}
	}
	for _, w := range p.Swaps {
		fmt.Fprintf(&b, "/@%d=%s", w.Step, strconv.Quote(w.Goroutine))
	}
	sep := byte('~')
	for _, n := range p.Drop {
		b.WriteByte(sep)
		sep = ','
		fmt.Fprint(&b, n)
	}
	for _, n := range p.DropCalls {
		b.WriteByte(sep)
		sep = ','
		fmt.Fprintf(&b, "c%d", n)
	}
	return b.String()
}

// ParsePath parses a path's text form.
func ParsePath(s string) (Path, error) {
	full := s
	bad := func(why string) (Path, error) { return Path{}, fmt.Errorf("dsttest: path %q: %s", full, why) }
	// Drops come last: "~N,N,cN" (a marker may hold '~' only inside
	// quotes, where what follows isn't digits, commas and c alone).
	var drop, dropCalls []int
	if j := strings.LastIndexByte(s, '~'); j >= 0 && strings.Trim(s[j+1:], "0123456789,c") == "" {
		for _, t := range strings.Split(s[j+1:], ",") {
			call := strings.HasPrefix(t, "c")
			n, err := strconv.Atoi(strings.TrimPrefix(t, "c"))
			if err != nil || n < 1 {
				return bad("a drop list is ~N,N,...,cN,... of fault events (N) and call faults (cN), each numbered from 1")
			}
			if call {
				dropCalls = append(dropCalls, n)
			} else {
				drop = append(drop, n)
			}
		}
		s = s[:j]
	}
	i := strings.IndexByte(s, '/')
	if i < 0 {
		i = len(s)
	}
	seed, err := strconv.ParseUint(s[:i], 10, 64)
	if err != nil || seed == 0 {
		return bad("the root seed must be a positive number")
	}
	p := Path{Seed: seed, Drop: drop, DropCalls: dropCalls}
	rest := s[i:]
	for rest != "" {
		if rest[0] != '/' {
			return bad("forks are separated by /")
		}
		rest = rest[1:]
		var f Fork
		switch {
		case strings.HasPrefix(strings.TrimLeft(strings.TrimPrefix(rest, "@"), "0123456789"), "=") && strings.HasPrefix(rest, "@"):
			j := strings.IndexByte(rest, '=')
			step, err := strconv.ParseUint(rest[1:j], 10, 64)
			if err != nil || step == 0 {
				return bad("a swap's step is a number from 1")
			}
			q, err := strconv.QuotedPrefix(rest[j+1:])
			if err != nil {
				return bad(`a swap is @STEP="GOROUTINE", the goroutine quoted`)
			}
			name, _ := strconv.Unquote(q)
			if name == "" {
				return bad("a swap names a goroutine")
			}
			if k := len(p.Swaps); k > 0 && p.Swaps[k-1].Step >= step {
				return bad("swaps go in ascending order of step, one per step")
			}
			p.Swaps = append(p.Swaps, Swap{Step: step, Goroutine: name})
			rest = rest[j+1+len(q):]
			continue
		case strings.HasPrefix(rest, "@"):
			j := strings.IndexByte(rest, ':')
			if j < 0 {
				return bad("a step fork is @STEP:SEED")
			}
			if f.Step, err = strconv.ParseUint(rest[1:j], 10, 64); err != nil {
				return bad("bad step")
			}
			rest = rest[j:]
		case strings.HasPrefix(rest, `"`):
			q, err := strconv.QuotedPrefix(rest)
			if err != nil {
				return bad("bad marker quoting")
			}
			f.Marker, _ = strconv.Unquote(q)
			if f.Marker == "" {
				return bad("a marker fork names a marker")
			}
			rest = rest[len(q):]
			j := strings.IndexByte(rest, ':')
			if !strings.HasPrefix(rest, "#") || j < 0 {
				return bad(`a marker fork is "MARKER"#N:SEED`)
			}
			if f.N, err = strconv.Atoi(rest[1:j]); err != nil || f.N < 1 {
				return bad("bad marker count")
			}
			rest = rest[j:]
		default:
			return bad(`a fork is @STEP:SEED or "MARKER"#N:SEED`)
		}
		j := strings.IndexByte(rest, '/')
		if j < 0 {
			j = len(rest)
		}
		seedText := rest[1:j]
		if t, ok := strings.CutSuffix(seedText, "!"); ok {
			seedText, f.Strike = t, true
		}
		if f.Seed, err = strconv.ParseUint(seedText, 10, 64); err != nil {
			return bad("bad fork seed")
		}
		rest = rest[j:]
		p.Forks = append(p.Forks, f)
	}
	return p, nil
}

// flag is the command-line flag that replays p.
func (p Path) flag() string {
	if len(p.Forks) == 0 && len(p.Drop) == 0 && len(p.DropCalls) == 0 && len(p.Swaps) == 0 {
		return fmt.Sprintf("-dst.seed=%d", p.Seed)
	}
	return "-dst.path=" + shellQuote(p.String())
}

// shellQuote is s as one shell word: in single quotes, each single quote
// in it closed, escaped and reopened ([path-text-replays]).
func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func (p Path) schedForks() []sched.Fork {
	var out []sched.Fork
	for _, f := range p.Forks {
		out = append(out, sched.Fork{Marker: f.Marker, N: f.N, Step: f.Step, Seed: f.Seed})
	}
	return out
}

// runFlag is the flag that picks the k-th call of Run, Sweep, Explore or
// Plants in a test.
func runFlag(k int) string { return fmt.Sprintf("-dst.run=%d", k) }

// replayCommand is the command that replays p in the test named name (its
// call-th Run, Sweep, Explore or Plants call, counted from 1; -dst.run
// when it is not the first): -race when the run had race detection, the
// build tags the test binary was built with, -run for the test, each
// level of a subtest's path anchored and quoted, -v so the event log shows,
// the package, then the path, -dst.v, the -dst flags the run had, as its
// record carries them (Result.detection, from detectionFlags), and what
// this process was built and run with (processReplayFlags:
// [replay-command]).
func replayCommand(name string, call int, p Path, detection []string) string {
	return replayWith(name, call, p, append(slices.Clone(detection), processReplayFlags()...))
}

// bundleReplayCommand is replayCommand for a bundle, which may be shared:
// without the values of the test's own flags and of -ldflags, any of which
// can be a secret, and the names of the flags it left out
// ([bundle-withholds-values]).
func bundleReplayCommand(name string, call int, p Path, detection []string) (line string, withheld []string) {
	var keep []string
	for _, f := range append(slices.Clone(detection), processReplayFlags()...) {
		switch {
		case f == "-race" || f == "-asan" || f == "-msan" || f == shortFlag || strings.HasPrefix(f, "-dst."):
			keep = append(keep, f)
		case isBuildFlag(f) && os.Getenv(envTestTarget) != "": // Bazel builds: never in its line
		default:
			n, _, _ := strings.Cut(f, "=")
			withheld = append(withheld, n)
		}
	}
	return replayWith(name, call, p, keep), withheld
}

// replayWith is the replay command with these flags.
func replayWith(name string, call int, p Path, detection []string) string {
	if target := os.Getenv(envTestTarget); target != "" {
		return bazelReplayLine(target, name, call, p, detection)
	}
	var tags, pkg string
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, s := range bi.Settings {
			if s.Key == "-tags" {
				tags = s.Value
			}
		}
		pkg = strings.TrimSuffix(bi.Path, ".test")
	}
	return replayLine(name, call, p, tags, pkg, detection)
}

// bazelReplayLine is the replay under Bazel, where the test binary is
// not a go test package: the target, the test chosen with --test_filter
// (which rules_go passes as -test.run) and the flags as --test_arg. It
// is told by TEST_TARGET, which Bazel sets for every test.
func bazelReplayLine(target, name string, call int, p Path, detection []string) string {
	race, detection := raceBuildFlag(detection)
	cmd := "bazel test " + target
	if race {
		cmd += " --@io_bazel_rules_go//go/config:race"
	}
	cmd += " --test_filter=" + shellQuote(execution.RunPattern(name)) + " --test_arg=" + p.flag() + " --test_arg=-dst.v"
	if call >= 2 {
		cmd += " --test_arg=" + runFlag(call)
	}
	for _, f := range detection {
		if !isBuildFlag(f) { // Bazel's own configuration builds the test
			cmd += " --test_arg=" + quoteArg(f)
		}
	}
	return cmd + " --test_output=streamed --cache_test_results=no"
}

func replayLine(name string, call int, p Path, tags, pkg string, detection []string) string {
	race, detection := raceBuildFlag(detection)
	cmd := "go test"
	if race {
		cmd += " -race"
	}
	// The flags by where go test takes them: a build's, its own (-short),
	// the kit's, and the test's, after -args.
	var kit, test []string
	short := false
	for _, f := range detection {
		switch {
		case isBuildFlag(f):
			cmd += " " + quoteArg(f)
		case f == shortFlag:
			short = true
		case strings.HasPrefix(f, "-dst."):
			kit = append(kit, f)
		default:
			test = append(test, f)
		}
	}
	if tags != "" {
		cmd += " -tags " + tags
	}
	cmd += " -run " + shellQuote(execution.RunPattern(name)) + " -v"
	if pkg != "" && pkg != bi0 {
		cmd += " " + pkg
	}
	cmd += " " + p.flag() + " -dst.v"
	if call >= 2 {
		cmd += " " + runFlag(call)
	}
	// Without them a leak, lockorder or strict seed's replay passes: it is
	// a fresh process. What Options say the test sets itself.
	for _, f := range kit {
		cmd += " " + quoteArg(f)
	}
	if short {
		cmd += " -short"
	}
	if len(test) > 0 { // -args: go test takes none of these for its own
		cmd += " -args"
		for _, f := range test {
			cmd += " " + quoteArg(f)
		}
	}
	return cmd
}

const shortFlag = "-test.short"

// isBuildFlag reports whether f, one of processReplayFlags', shapes the
// test binary's build.
func isBuildFlag(f string) bool {
	return f == "-asan" || f == "-msan" || strings.HasPrefix(f, "-ldflags=")
}

// quoteArg is s as one shell word, quoted only if it has to be.
func quoteArg(s string) string {
	for _, r := range s {
		if !strings.ContainsRune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_@%+=:,./-", r) {
			return shellQuote(s)
		}
	}
	return s
}

// processReplayFlags is what this process was built and run with that a
// replay needs too, and that no run's record carries: the build's -race,
// -asan, -msan and -ldflags (-tags the line has by itself), -short, and
// every flag the command line gave that is neither go test's nor the
// kit's, so the test's own. A variable: a test of the line's text clears
// it.
var processReplayFlags = func() []string {
	var out []string
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, s := range bi.Settings {
			switch {
			case (s.Key == "-race" || s.Key == "-asan" || s.Key == "-msan") && s.Value == "true":
				out = append(out, s.Key)
			case s.Key == "-ldflags" && s.Value != "":
				out = append(out, "-ldflags="+s.Value)
			}
		}
	}
	if testing.Testing() && testing.Short() {
		out = append(out, shortFlag)
	}
	flag.Visit(func(f *flag.Flag) {
		if !strings.HasPrefix(f.Name, "test.") && !strings.HasPrefix(f.Name, "dst.") {
			out = append(out, "-"+f.Name+"="+f.Value.String())
		}
	})
	return out
}

// raceBuildFlag takes "-race" out of a run's detection flags: the run had
// race detection, and its replay needs a -race build, which is a build
// flag, not the test binary's.
func raceBuildFlag(detection []string) (bool, []string) {
	var rest []string
	race := false
	for _, f := range detection {
		if f == "-race" {
			race = true
		} else {
			rest = append(rest, f)
		}
	}
	return race, rest
}

// bi0 is the package path of a test binary built from files named on
// the command line, which go test can't be given back.
const bi0 = "command-line-arguments"
