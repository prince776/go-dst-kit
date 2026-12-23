package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/prince776/go-dst-kit/internal/bundle"
	"github.com/prince776/go-dst-kit/internal/moment"
)

// debugScript is the kit's Delve script: where, goto, watches. dst writes
// it, behind a generated header, next to the bundle's debug binary.
//
//go:embed debug.star
var debugScript string

// minDelve is the oldest Delve whose restart with new arguments, Starlark
// commands (dlv_command, eval, toggle_breakpoint) and hardcoded-breakpoint
// stops this session was run against.
const minDelve = "1.27.2"

// debugBuild is what the debug binary is built with besides the bundle's
// flags: no optimisation, so a breakpoint in the program's code is where
// it looks and its variables are there. Inlining stays on (no -l): a
// goroutine is named after its function, and a closure declared in a
// function that is inlined is named after the function it was inlined
// into (TestPlanted.setup.func1 in the bundle's build, setup.func1 with
// -l). Inlining is decided before the optimiser runs, so with -N alone
// every function of the bundle's build keeps its name (measured on the
// tutorial's ch6, dsttest, workerpool and hubnet test binaries: only four
// runtime intrinsics differ), and the debug binary's goroutines are the
// bundle's: a swap path replays, and `goroutines -l` reads like the
// timeline. Delve steps through inlined calls and shows their variables.
//
// Verified:
//   - [debug-binary-keeps-names] The debug binary names goroutines as the
//     bundle's build does: a goroutine started in a closure of an inlined
//     helper has the bundle's name there, and a path whose swap names it
//     replays the bundle's failure on the debug binary.
const debugBuild = "-gcflags=all=-N"

// debugTimeout stops a Delve session that runs this long (tests only; 0:
// none).
var debugTimeout time.Duration

func debugCmd(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("debug", flag.ContinueOnError)
	at := fs.String("at", "", "the moment to stop at, as the second argument gives it (a step number: dst trace shows each event's)")
	printOnly := fs.Bool("print", false, "print the dlv test command that stops at the step, and start nothing")
	script := fs.Bool("script", false, "print the path of the Delve init file that has the kit's commands (for starting Delve yourself), and start nothing")
	vscode := fs.Bool("vscode", false, "print a VS Code launch.json configuration that stops at the moment, and start nothing")
	dir := fs.String("dir", ".", "build the test binary from here (in the module that has the test)")
	pos, err := parseN(fs, args, 1, 2)
	if err != nil {
		return err
	}
	b, err := bundle.Read(pos[0])
	if err != nil {
		return err
	}
	m := strings.TrimSpace(*at)
	if len(pos) == 2 {
		if m != "" {
			return usageError{fs, errors.New("the moment is given twice (-at and an argument)")}
		}
		m = strings.TrimSpace(pos[1])
	}
	if *printOnly {
		step := b.Manifest.Failure.Step
		if m != "" {
			r, err := moment.Resolve(b, m, 0)
			if err != nil {
				return err
			}
			step = r.Step
		}
		// The line is only printed, but it starts a run that reads the same
		// variables: say if this environment isn't the failing run's, as
		// the commands that start the run refuse.
		if err := checkEnv(b.Manifest, "dst debug "+filepath.Clean(pos[0])+" "+quoteIf(strconv.FormatUint(step, 10))); err != nil {
			fmt.Fprintf(warn, "dst debug: warning: %v\n", err)
		}
		warnWithheld(b.Manifest.Withheld)
		if s := bundle.SetByHand(b.Manifest.Env); s != "" {
			fmt.Fprintf(warn, "dst debug: warning: %s\n", s)
		}
		fmt.Fprintln(out, debugCommand(b.Manifest, step))
		return nil
	}
	if m == "" {
		m = "fail"
	}
	bundleDir, err := filepath.Abs(pos[0])
	if err != nil {
		return err
	}
	if _, err := moment.Resolve(b, m, 0); err != nil {
		return err // a moment that names nothing starts nothing
	}
	if !*script && !*vscode { // those start nothing
		if err := checkEnv(b.Manifest, "dst debug "+filepath.Clean(pos[0])+" "+quoteIf(m)); err != nil {
			return err
		}
	}
	s, err := prepareDebug(b, bundleDir, *dir, m, os.Stderr)
	if err != nil {
		return err
	}
	switch {
	case *script:
		fmt.Fprintln(out, s.init)
		fmt.Fprintf(os.Stderr, "start Delve with it:\n  %s\n", s.dlvLine())
		return nil
	case *vscode:
		return s.writeVSCode(out, "dst: "+b.Manifest.Test+" "+m, b.Manifest.Env)
	}
	if res, rerr := moment.Resolve(b, m, 0); rerr == nil {
		if f := b.Manifest.Failure; f.Step > 0 && res.Step >= f.Step {
			a, err := parseReplay(b.Manifest)
			if err != nil {
				return err
			}
			if err := confirmFails(context.Background(), b, s.bin, s.pkgDir, a); err != nil {
				return err
			}
		} else if note := envValuesNote(b.Manifest); note != "" {
			fmt.Fprintf(os.Stderr, "dst debug: %s\n", note)
		}
	}
	dlv, err := findDelve()
	if err != nil {
		return err
	}
	dargs := s.dlvArgs()
	if fi, err := os.Stdin.Stat(); err == nil && fi.Mode()&os.ModeCharDevice == 0 {
		// Commands piped in (a script, a test): Delve asks for this.
		dargs = append([]string{dargs[0], "--allow-non-terminal-interactive=true"}, dargs[1:]...)
	}
	ctx := context.Background()
	if debugTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, debugTimeout)
		defer cancel()
	}
	cmd := exec.CommandContext(ctx, dlv, dargs...)
	cmd.Dir = s.pkgDir
	if !isTerminal(out) {
		// Delve colours its output unless TERM is dumb, a pipe or a file
		// included: escape codes in a log or an agent's output.
		cmd.Env = append(os.Environ(), "TERM=dumb")
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, out, os.Stderr
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			if ctx.Err() != nil { // the session's time limit (tests)
				return nil
			}
			return exitError{max(ee.ExitCode(), 1)} // Delve said why
		}
		return err
	}
	return nil
}

// isTerminal reports whether w is a terminal.
func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// debugSession is what a Delve session needs: the debug binary, the
// replay's arguments and the files that load the kit's commands.
type debugSession struct {
	bin, pkgDir string
	argv        []string // the run's arguments, the stop included
	script      string
	init        string
}

func (s *debugSession) dlvArgs() []string {
	return append([]string{"exec", s.bin, "--init", s.init, "--"}, s.argv...)
}

func (s *debugSession) dlvLine() string {
	parts := []string{"dlv"}
	for _, a := range s.dlvArgs() {
		parts = append(parts, quoteIf(a))
	}
	return strings.Join(parts, " ")
}

// debugBase is the replay's arguments a debug run takes, with where its
// moments resolve.
func debugBase(a replayArgs, bundleDir string) []string {
	return append(append([]string{}, a.test...), "-dst.momentsfrom="+bundleDir, "-dst.bundle=off")
}

// prepareDebug builds (or finds) the debug binary of the bundle's package
// and writes the Starlark script and the init file next to it.
func prepareDebug(b *bundle.Bundle, bundleDir, modDir, m string, note io.Writer) (*debugSession, error) {
	a, err := parseReplay(b.Manifest)
	if err != nil {
		return nil, err
	}
	a.build = append(a.build, debugBuild)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	t0 := time.Now()
	bin, pkgDir, built, err := testBinary(ctx, bundleDir, modDir, a)
	if err != nil {
		return nil, err
	}
	if built {
		fmt.Fprintf(note, "built the debug test binary in %v (kept in %s)\n", time.Since(t0).Round(time.Millisecond), filepath.Dir(bin))
	}
	base := debugBase(a, bundleDir)
	cache := filepath.Dir(bin)
	s := &debugSession{bin: bin, pkgDir: pkgDir, argv: append(append([]string{}, base...), "-dst.breakat="+m)}
	s.script = filepath.Join(cache, "debug.star")
	s.init = filepath.Join(cache, "debug.init")
	if err := os.WriteFile(s.script, []byte(debugHeader(base)+debugScript), 0o644); err != nil {
		return nil, err
	}
	if err := os.WriteFile(s.init, []byte("source "+s.script+"\nkitstart\n"), 0o644); err != nil {
		return nil, err
	}
	return s, nil
}

// debugHeader is the generated start of the script: the arguments goto
// restarts the run with (the breakat and from are added), and the
// variable the test binary fills at its stop.
func debugHeader(base []string) string {
	q := make([]string, len(base))
	for i, w := range base {
		q[i] = strconv.Quote(w)
	}
	return "DST_BASE = [" + strings.Join(q, ", ") + "]\nDST_VARS = \"dsttest.debugWhere\"\n\n"
}

// envPlaceholder stands for a variable's value in a printed configuration:
// the bundle records that a variable was set, never its value.
const envPlaceholder = "<the value it had when the seed failed>"

func (s *debugSession) writeVSCode(out io.Writer, name string, env []bundle.EnvVar) error {
	conf := map[string]any{
		"name":    name,
		"type":    "go",
		"request": "launch",
		"mode":    "exec",
		"program": s.bin,
		"cwd":     s.pkgDir,
		"args":    s.argv,
	}
	// The variables the run read: without them the test plays another run
	// (or skips, and Delve exits with no stop).
	vars := map[string]string{}
	for _, e := range env {
		if e.Set && !e.SetByTest {
			vars[e.Name] = envPlaceholder
		}
	}
	if len(vars) > 0 {
		conf["env"] = vars
	}
	cfg := map[string]any{"version": "0.2.0", "configurations": []map[string]any{conf}}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(cfg)
}

var delveVersionRe = regexp.MustCompile(`Version:\s*(\d+)\.(\d+)\.(\d+)`)

// findDelve finds dlv (DST_DLV, the PATH, GOBIN, GOPATH/bin) and checks
// its version against minDelve.
func findDelve() (string, error) {
	path := os.Getenv("DST_DLV")
	if path == "" {
		path, _ = exec.LookPath("dlv")
	} else if !fileExists(path) {
		return "", fmt.Errorf("DST_DLV=%s: no such file", path)
	}
	if path == "" {
		for _, e := range []string{"GOBIN", "GOPATH"} {
			if out, err := exec.Command("go", "env", e).Output(); err == nil {
				d := strings.TrimSpace(string(out))
				if e == "GOPATH" {
					d = filepath.Join(strings.Split(d, string(os.PathListSeparator))[0], "bin")
				}
				if d == "" {
					continue
				}
				if p := filepath.Join(d, "dlv"); fileExists(p) {
					path = p
					break
				}
			}
		}
	}
	if path == "" {
		return "", fmt.Errorf("dst debug needs Delve (dlv, version %s or newer), and none is on the PATH or in Go's bin directory.\ninstall it:  go install github.com/go-delve/delve/cmd/dlv@latest", minDelve)
	}
	out, err := exec.Command(path, "version").Output()
	if err != nil {
		return "", fmt.Errorf("%s version: %v", path, err)
	}
	if err := checkDelve(string(out)); err != nil {
		return "", fmt.Errorf("%s: %v", path, err)
	}
	return path, nil
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }

// checkDelve is nil if the output of dlv version names a version of at
// least minDelve.
func checkDelve(out string) error {
	g := delveVersionRe.FindStringSubmatch(out)
	if g == nil {
		return fmt.Errorf("dlv version printed no version number (%q); need %s or newer", strings.TrimSpace(out), minDelve)
	}
	have := [3]int{}
	for i := range have {
		have[i], _ = strconv.Atoi(g[i+1])
	}
	want := [3]int{}
	for i, w := range strings.Split(minDelve, ".") {
		want[i], _ = strconv.Atoi(w)
	}
	for i := range have {
		if have[i] != want[i] {
			if have[i] > want[i] {
				return nil
			}
			return fmt.Errorf("Delve %d.%d.%d is older than %s, the oldest dst debug is run against.\nupdate it:  go install github.com/go-delve/delve/cmd/dlv@latest", have[0], have[1], have[2], minDelve)
		}
	}
	return nil
}
