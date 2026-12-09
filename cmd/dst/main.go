// Command dst reads the failure bundles dsttest writes (a failing seed's
// "bundle: DIR" line) and replays them.
//
//	dst explain BUNDLE [-json]   what failed, where to look first
//	dst trace BUNDLE [filters]   the run's events, filtered
//	dst diff A B [-around N]     two bundles: their differences, then the first diverging event
//	dst replay BUNDLE            rerun it (go test), and check it replays the same
//	dst debug BUNDLE [-at STEP]  the dlv command that stops at that step (default: the failing one)
//	dst timeline BUNDLE          writes the bundle's timeline page and prints its URL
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
//   - [diff-first-divergence] diff names the first event two bundles
//     differ at, with its step; a bundle and itself are the same run.
//   - [diff-shows-the-step] diff of two bundles whose runs were scheduled
//     differently names the first step they differ at (each run's
//     goroutine and code there, and the steps before it), even when every
//     logged event is the same; it never calls them the same. A bundle
//     with no step log (before dst-bundle/2.1) is said to have none.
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
// Depends on: internal/bundle, internal/bundle/htmlpage
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// commands are dst's commands, in usage order, with their synopses.
var commands = []struct {
	name, synopsis string
	run            func([]string, io.Writer) error
}{
	{"explain", "dst explain BUNDLE [-json] [-window D] [-last N]", explainCmd},
	{"trace", "dst trace BUNDLE [-host H] [-goroutine G] [-kind K] [-from D] [-to D] [-around N] [-json]", traceCmd},
	{"diff", "dst diff A B [-around N]", diffCmd},
	{"replay", "dst replay BUNDLE [-dir DIR] [-n]", replayCmd},
	{"debug", "dst debug BUNDLE [-at STEP]", debugCmd},
	{"timeline", "dst timeline BUNDLE", timelineCmd},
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
	}
	fmt.Fprintf(errw, "dst %s: %v\n", name, err)
	if name == "diff" {
		return 2
	}
	return 1
}
