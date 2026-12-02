// Command dst reads the failure bundles dsttest writes (a failing seed's
// "bundle: DIR" line) and replays them.
//
//	dst explain BUNDLE [-json]   what failed, where to look first
//	dst trace BUNDLE [filters]   the run's events, filtered
//	dst diff A B                 two bundles: their differences, then the first diverging event
//	dst replay BUNDLE            rerun it (go test), and check it replays the same
//	dst debug BUNDLE -at STEP    the dlv command that stops at that step
//	dst open BUNDLE              the timeline page's path (index.html)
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
//   - [dst-replay-checks] replay runs the bundle's replay command and
//     reports whether it reproduced the bundle's fingerprint.
//
// Depends on: internal/bundle
package main

import (
	"fmt"
	"io"
	"os"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

const usage = `usage:
  dst explain BUNDLE [-json] [-window D] [-last N]
  dst trace BUNDLE [-host H] [-goroutine G] [-kind K] [-from D] [-to D] [-around N] [-json]
  dst diff A B
  dst replay BUNDLE [-dir DIR] [-n]
  dst debug BUNDLE -at STEP
  dst open BUNDLE
`

// run runs one command, returning the exit code.
func run(args []string, out, errw io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(errw, usage)
		return 2
	}
	cmds := map[string]func([]string, io.Writer) error{
		"explain": explainCmd, "trace": traceCmd, "diff": diffCmd,
		"replay": replayCmd, "debug": debugCmd, "open": openCmd,
	}
	cmd, ok := cmds[args[0]]
	if !ok {
		fmt.Fprintf(errw, "dst: unknown command %q\n%s", args[0], usage)
		return 2
	}
	if err := cmd(args[1:], out); err != nil {
		fmt.Fprintf(errw, "dst %s: %v\n", args[0], err)
		return 1
	}
	return 0
}
