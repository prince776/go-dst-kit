// Command dst reads the failure bundles dsttest writes (a failing seed's
// "bundle: DIR" line) and replays them.
//
//	dst explain BUNDLE [MOMENT]  what failed, where to look first; or the cluster at a moment
//	dst trace BUNDLE [filters]   the run's events, filtered
//	dst diff A B [-around N]     two bundles: their differences, then the first diverging event
//	dst replay BUNDLE            rerun it (go test), and check it replays the same
//	dst debug BUNDLE [MOMENT]    a Delve session stopped at the moment (default: the failure), with where, goto and watches
//	dst timeline BUNDLE [-serve] writes the bundle's timeline page and prints its URL; -serve serves it with a step slider and explain at each step
//	dst why BUNDLE               when the failure became certain (forks of the run), and the faults it needs
//	dst help [COMMAND]           this, or a command's flags (also dst COMMAND -h)
//
// Exit codes: 0 done (diff: the bundles are the same run); 1 the command
// failed (diff: the bundles differ); 2 a usage error (an unknown command
// or flag, the wrong arguments), or diff couldn't compare.
//
// The bundle format and this command's output are experimental in v1:
// that a bundle is written, and its replay command, are stable.
//
// Install: go install github.com/prince776/go-dst-kit/cmd/dst@latest
//
// Verified:
//   - [explain-points-home] explain ranks first a panic's planted line,
//     or, for a broken Always, the code the failing step ran and then the
//     check; it names the goroutine that took the failing step.
//   - [explain-names-stuck] For a stuck failure, explain lists each stuck
//     goroutine first among those involved, with what it waits on, and
//     ranks its innermost user frame among the places to look first; the
//     bundle's summary of goroutines lists it under the test's own host.
//   - [explain-moment-is-the-step] explain BUNDLE MOMENT replays the
//     bundle's run on a test binary kept in the bundle's directory (built
//     once, rebuilt when the program's code or the toolchain changes) to
//     the start of the step the moment names, and prints the cluster
//     there in explain's own shape (the goroutines with their waits and
//     wakers, the faults active, the components); without a moment (or at
//     "fail") it is the offline explanation, its goroutines with their
//     wakers read from the step list.
//   - [explain-says-just-after] An event moment (fault, log, mark, watch)
//     shows the cluster at the start of the step after the event's, and
//     says "just after" it, naming the event (a fault by its class and
//     target); any other moment says "just before" the goroutine that
//     runs.
//   - [explain-groups-and-shortens] Goroutines of one host in the same
//     state with the same wait and stack are printed once, each one's
//     waker under the group; stack sites are the package's last element,
//     the function and the file's base name and line (-json: stack_full
//     keeps the path); the next goroutine "runs this step".
//   - [explain-events-say-their-kind-once] An event under a goroutine in
//     explain's output is shown with its kind once: a net event's
//     "network: " and a mark's "mark: " are not repeated after the kind.
//   - [env-checked-before-replay] dst explain and dst debug compare the
//     environment variables the bundle says the run read (names, and
//     whether each was set when the seed failed) with the current
//     environment before they replay: one set then and unset now, or the
//     reverse, stops the command with a message that names it and says how
//     to run it again. Without recorded names nothing is checked.
//   - [explain-failure-says-where-it-is] explain at a moment before the
//     failing step says the run fails later, at which step and time, with
//     the failure message's first line and where the whole is (-json); a
//     failure reported when the run ends (a Final check, a race, lock-order
//     or leak report) says its failing step is the check's or the report's,
//     not the cause's; a linearizability report is cut to the operations
//     around the violating one, with its times as moments.
//   - [explain-end-reports-look-at-their-sites] For those failures "look
//     first" is the check's own place, the user's sites its message or
//     report names in its order, and (for a Final) the watches' last
//     changes; never the failing step's goroutine or code.
//   - [explain-condenses-truthfully] A watch the runner turned off shows
//     "off since step N" and why, not a value; a chain of 3 or more
//     changes of one watch (no other change of it between, each from the
//     last one's value) is one line with the first value, the last, the
//     count and the steps, and any other changes are listed as they are; one fault event's links (a partition) are one line, with both
//     sides named; none of it drops what the -json form has.
//   - [callback-wake-worded-once] The failure view and a moment word a
//     callback's wake with one function: "a callback" with the same
//     parenthesis, naming the machine when it is known ("the devices on
//     app" for a host's devices, never the kit's internal process name).
//   - [debug-print-warns-on-env] debug -print prints the line as it was,
//     and warns on stderr when a variable the run read is set now and
//     wasn't, or the reverse, as the commands that start the run refuse.
//   - [debug-no-colours-off-terminal] When the output isn't a terminal,
//     Delve is started with TERM=dumb, so a log or a pipe holds no
//     escape codes.
//   - [trace-says-datagrams-are-not-events] trace -kind net lists the
//     network's own events; its help says datagrams' sends and
//     deliveries are not among them and where they are.
//   - [env-set-by-test-not-asked] A variable the bundle records as set by the test
//     itself (set_by_test: the test's own os.Setenv or t.Setenv, before or
//     inside the run) is never asked of the user: no refusal, no NAME=…
//     in a command or a configuration it hands out.
//   - [replay-fails-as-bundle] dst explain at the failing step or after
//     it, dst debug there and dst why's baseline refuse when the replay of
//     the bundle's path doesn't fail the way the bundle's run did (it
//     passes, or fails with another kind or check): an environment
//     variable's value (the bundle records names only) or the code
//     differs, and the refusal names the variables. A moment before the
//     failure carries one line saying the replay can't confirm values.
//   - [explain-moment-detects-drift] A replay whose decisions or random
//     draws at that step differ from the bundle's is refused, naming the
//     first step at which the run differs: the code was edited or built
//     differently since the bundle was written.
//   - [why-detects-drift] dst why replays the failing path once before
//     it searches, and refuses as explain does (the same text, naming the
//     first step that differs) when it isn't the bundle's run, and when
//     the replay fails as another kind or check than the bundle's.
//   - [debug-starts-delve] debug starts `dlv exec` on the bundle's test
//     binary (built without optimisation, kept beside the bundle) with
//     the kit's script as its init file, the replay's arguments,
//     -dst.momentsfrom=BUNDLE and -dst.breakat=MOMENT, in the test's
//     package directory; the script's goto restarts it with
//     -dst.breakat=MOMENT and -dst.from=the current step, the user's
//     breakpoints off on the way and on at the moment. -print is the old
//     dlv test line, -script the init file's path, -vscode a launch.json
//     entry; a moment that names nothing, a missing Delve and one older
//     than the minimum start nothing, and say how to fix it.
//   - [debug-delve-version] Only a Delve older than the minimum is
//     refused.
//   - [debug-session-real-delve] In a session with a real Delve, the
//     stop at the start, each goto and each where are at the step
//     explain resolves for the moment; the user's breakpoints survive a
//     goto and don't stop the replay on its way; watches shows the
//     values; a moment that doesn't resolve leaves the session where it
//     was, with the resolver's error. Each stop is in the program's code,
//     on the topmost frame (next works at once, and into is a no-op):
//     the kit runs from the trap to the program's frame, so the
//     program's state and the step are the trap's; when the step ends
//     before it gets there, [debug-step-is-true] and [debug-session-step-is-true] say what the stop is.
//   - [debug-session-step-is-true] After a stop, the step a session names is the
//     scheduler's: the header, where and `print dsttest.debugSched.steps`
//     agree. A step whose goroutine waits again inside a call of the
//     standard library or a device (so that it never returns to the
//     program's frame before it ends) is not run on to a later step: the
//     session replays to the trap, selects the program's frame there
//     (list, locals and print show your code) and says the step doesn't
//     return to your code. A goto outside the run is refused as explain
//     refuses it, and the session stays where it was; a step of the
//     kit's own goroutine says so; where's waker is explain's for that
//     step and goroutine, never another.
//   - [trace-takes-moments] trace -at MOMENT shows the events around the
//     moment's step, and -from and -to take a moment as well as a
//     duration.
//   - [diff-first-divergence] diff names the first event two bundles
//     differ at, with its step; a bundle and itself are the same run.
//   - [diff-shows-the-step] diff of two bundles whose runs were scheduled
//     differently names the first step they differ at (each run's
//     goroutine and code there, and the steps before it), even when every
//     logged event is the same; it never calls them the same. A bundle
//     with no step log (before dst-bundle/2.1) is said to have none.
//   - [timeline-serves-explain] timeline -serve serves the bundle's page
//     on 127.0.0.1 only (a request from elsewhere, or naming another
//     host or origin, is refused); its /api/explain?moment=M answers what
//     explain -json gives for M; replays run one at a time and a newer
//     request cancels an older one; a moment whose replay fails (a
//     moment that names nothing, drift, a changed environment) answers
//     its error, which the page shows in its panel. Its /api/source
//     serves the lines around one line of a .go file, and only of a file
//     that a frame of a capture this server answered names (any other
//     path, a ../ one, a non-.go one, a file no capture named: refused),
//     under the same host and origin checks. The page, opened from disk,
//     needs no server.
//   - [why-explains-the-seed] why BUNDLE runs the bundle's test binary
//     (explain's cached one) with -dst.why, which forks the seed's run
//     through the test's worker pool, and reports when the failure became
//     certain (the curve, the verdict, the window with the bundle's events
//     and steps in it), what it needs (the numbered faults, each with
//     the step it fired in and its moment) and what single change avoids
//     it (each change that avoids it with where its goroutines were, the
//     luck check's futures and the path that replays it; the passes on
//     this path only; the changes that fail another way; how many were
//     tried of how many); -when-only skips the last two, -trials 0 the
//     last, -json gives it all.
//   - [dst-reads-released-bundles] Every bundle an earlier release wrote
//     (internal/compat/testdata/vX.Y.Z/bundle, one directory per release)
//     opens: explain names its failure, trace lists its events, timeline
//     writes its page, and each exits 0.
//   - [dst-replay-checks] replay runs the bundle's replay command and
//     reports whether it reproduced the bundle's fingerprint.
//   - [dst-exit-codes] dst, dst help and COMMAND -h print usage and exit
//     0 (dst alone: 2); a usage error exits 2 with the command's usage;
//     diff exits 0 for the same run, 1 when the bundles differ, 2 when it
//     can't read one.
//
// Depends on: internal/bundle, internal/bundle/htmlpage, internal/moment
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
)

// warn is where a command's warnings go (stderr; a test replaces it).
var warn io.Writer = os.Stderr

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// commands are dst's commands, in usage order, with their synopses.
var commands = []struct {
	name, synopsis string
	run            func([]string, io.Writer) error
}{
	{"explain", "dst explain BUNDLE [MOMENT] [-json] [-window D] [-last N] [-dir DIR]", explainCmd},
	{"trace", "dst trace BUNDLE [-host H] [-goroutine G] [-kind K] [-from D|MOMENT] [-to D|MOMENT] [-at MOMENT] [-around N] [-json]", traceCmd},
	{"diff", "dst diff A B [-around N]", diffCmd},
	{"replay", "dst replay BUNDLE [-dir DIR] [-n]", replayCmd},
	{"debug", "dst debug BUNDLE [MOMENT] [-at MOMENT] [-print] [-script] [-vscode] [-dir DIR]", debugCmd},
	{"timeline", "dst timeline BUNDLE [-serve] [-dir DIR]", timelineCmd},
	{"why", "dst why BUNDLE [-k N] [-grid N] [-window N] [-budget N] [-when-only] [-needs N] [-trials N] [-same sig] [-json] [-dir DIR]", whyCmd},
}

func usage() string {
	s := "usage:\n"
	for _, c := range commands {
		s += "  " + c.synopsis + "\n"
	}
	return s + "  dst help [COMMAND]\n"
}

// usageError is a command line a command can't run (exit 2); helpError a
// command's -h (exit 0). Both print the command's flags.
type usageError struct {
	fs  *flag.FlagSet
	err error
}

func (e usageError) Error() string { return e.err.Error() }

type helpError struct{ fs *flag.FlagSet }

func (helpError) Error() string { return "help" }

// exitError is a program the command ran (Delve) that exited with a
// code: dst exits with it and prints nothing more, the program having
// said why.
type exitError struct{ code int }

func (e exitError) Error() string { return fmt.Sprintf("exit status %d", e.code) }

// errDiffer is diff's answer when the bundles differ (exit 1).
var errDiffer = errors.New("the bundles differ")

// run runs one command, returning the exit code ([dst-exit-codes]).
func run(args []string, out, errw io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(errw, usage())
		return 2
	}
	name := args[0]
	switch name {
	case "help", "-h", "-help", "--help":
		if len(args) > 1 && name == "help" {
			return run([]string{args[1], "-h"}, out, errw)
		}
		fmt.Fprint(out, usage())
		return 0
	}
	i := slices.IndexFunc(commands, func(c struct {
		name, synopsis string
		run            func([]string, io.Writer) error
	}) bool {
		return c.name == name
	})
	if i < 0 {
		fmt.Fprintf(errw, "dst: unknown command %q\n%s", name, usage())
		return 2
	}
	c := commands[i]
	err := c.run(args[1:], out)
	var he helpError
	var ue usageError
	var xe exitError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &he):
		fmt.Fprintf(out, "usage: %s\n", c.synopsis)
		he.fs.SetOutput(out)
		he.fs.PrintDefaults()
		return 0
	case errors.As(err, &ue):
		fmt.Fprintf(errw, "dst %s: %v\nusage: %s\n", name, ue.err, c.synopsis)
		ue.fs.SetOutput(errw)
		ue.fs.PrintDefaults()
		return 2
	case errors.Is(err, errDiffer):
		return 1
	case errors.As(err, &xe):
		return xe.code // the program the command ran said why
	}
	fmt.Fprintf(errw, "dst %s: %v\n", name, err)
	if name == "diff" {
		return 2
	}
	return 1
}
