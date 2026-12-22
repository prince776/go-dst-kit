package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/prince776/go-dst-kit/internal/bundle"
	"github.com/prince776/go-dst-kit/internal/bundle/htmlpage"
	"github.com/prince776/go-dst-kit/internal/moment"
)

// parse splits args into the positional ones (n of them, first) and the
// flags of fs, in any order.
func parse(fs *flag.FlagSet, args []string, n int) ([]string, error) {
	return parseN(fs, args, n, n)
}

// parseN is parse for lo to hi positional arguments.
func parseN(fs *flag.FlagSet, args []string, lo, hi int) ([]string, error) {
	fs.SetOutput(io.Discard)
	var pos []string
	for {
		// A relative moment (-1, +3) is a positional argument, not a flag:
		// parse up to the first one, unless it is a flag's value.
		chunk, rel, rest := args, "", []string(nil)
		if i := relMomentAt(fs, args); i >= 0 {
			chunk, rel, rest = args[:i], args[i], args[i+1:]
		}
		for {
			if err := fs.Parse(chunk); errors.Is(err, flag.ErrHelp) {
				return nil, helpError{fs}
			} else if err != nil {
				return nil, usageError{fs, err}
			}
			chunk = fs.Args()
			if len(chunk) == 0 {
				break
			}
			pos = append(pos, chunk[0])
			chunk = chunk[1:]
		}
		if rel != "" {
			pos = append(pos, rel)
		}
		args = rest
		if rel == "" {
			break
		}
	}
	if len(pos) < lo || len(pos) > hi {
		want := fmt.Sprintf("%d bundle(s)", lo)
		if hi != lo {
			want = fmt.Sprintf("a bundle and at most %d moment", hi-lo)
		}
		return nil, usageError{fs, fmt.Errorf("want %s, got %d arguments: %q", want, len(pos), pos)}
	}
	return pos, nil
}

var relMomentRe = regexp.MustCompile(`^[-+][0-9]+$`)

// relMomentAt is the index of the first argument that is a relative moment
// (-1, +3) and not the value of a flag before it, or -1.
func relMomentAt(fs *flag.FlagSet, args []string) int {
	for i, a := range args {
		if a == "--" {
			return -1
		}
		if !relMomentRe.MatchString(a) {
			continue
		}
		if i > 0 && strings.HasPrefix(args[i-1], "-") && !strings.Contains(args[i-1], "=") {
			name := strings.TrimLeft(args[i-1], "-")
			if f := fs.Lookup(name); f != nil {
				if bf, ok := f.Value.(interface{ IsBoolFlag() bool }); !ok || !bf.IsBoolFlag() {
					continue // the flag's value
				}
			}
		}
		return i
	}
	return -1
}

func line(e bundle.Event) string {
	where := e.Host
	if e.Process != "" && e.Process != e.Host {
		where = e.Process
	}
	return fmt.Sprintf("%8d %14v  %-10s %-20s %-6s %s", e.Step, time.Duration(e.Time), where, e.Goroutine, e.Kind, e.Text())
}

// recentLine is line for a goroutine's recent events (the same: each kind
// is printed once, with the message without the prefix that repeats it).
func recentLine(e bundle.Event) string { return line(e) }

// failureIndex is the failure event's index (the last "check" event), or
// len(events).
func failureIndex(evs []bundle.Event) int {
	for i := len(evs) - 1; i >= 0; i-- {
		if evs[i].Kind == "check" {
			return i
		}
	}
	return len(evs)
}

// ---- trace ----

func traceCmd(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("trace", flag.ContinueOnError)
	host := fs.String("host", "", "only this host's (or process's) events")
	g := fs.String("goroutine", "", "only this goroutine's events (a substring)")
	kind := fs.String("kind", "", "only these kinds (comma-separated: sched,fault,disk,net,point,mark,watch,check,user; log is user). net is the network's own events (streams, partitions, resets); datagrams' sends and deliveries are not events here: a goroutine woken by one says so in dst explain, and the bundle's links.tsv.gz has them")
	from := fs.String("from", "", "from this simulated time (a duration) or moment (fault 4, log \"applied\", a step)")
	to := fs.String("to", "", "until this simulated time (a duration) or moment (default: the end)")
	at := fs.String("at", "", "around this moment (fault 4, t=12ms, log \"applied\", a step): the events of its step (all of them), with -around N more before and after (default 10); the filters pick the events first; not with -from/-to")
	around := fs.Int("around", -1, "only the N events before and after the failure (or the -at moment; 0 is just its step)")
	asJSON := fs.Bool("json", false, "JSONL, as events.jsonl")
	pos, err := parse(fs, args, 1)
	if err != nil {
		return err
	}
	b, err := bundle.Read(pos[0])
	if err != nil {
		return err
	}
	evs := b.Events
	// A bound is a duration (simulated time) or a moment (a step).
	bound := func(flagName, v string) (d time.Duration, step uint64, err error) {
		if v == "" {
			return 0, 0, nil
		}
		if d, err := time.ParseDuration(v); err == nil {
			return d, 0, nil
		}
		r, err := moment.Resolve(b, v, 0)
		if err != nil {
			return 0, 0, fmt.Errorf("-%s: %w", flagName, err)
		}
		return 0, eventOrStep(r), nil
	}
	fromD, fromStep, err := bound("from", *from)
	if err != nil {
		return err
	}
	toD, toStep, err := bound("to", *to)
	if err != nil {
		return err
	}
	kinds := map[string]bool{}
	for _, k := range strings.Split(*kind, ",") {
		if k == "log" { // the moment kind's name for the program's own lines
			k = "user"
		}
		if k != "" {
			kinds[k] = true
		}
	}
	// wanted is the event filters (not the window).
	wanted := func(e bundle.Event) bool {
		switch {
		case *host != "" && e.Host != *host && e.Process != *host:
		case *g != "" && !strings.Contains(e.Goroutine, *g):
		case len(kinds) > 0 && !kinds[e.Kind]:
		case time.Duration(e.Time) < fromD, toD > 0 && time.Duration(e.Time) > toD:
		case e.Step < fromStep, toStep > 0 && e.Step > toStep:
		default:
			return true
		}
		return false
	}
	note := ""
	switch {
	case *at != "":
		if *from != "" || *to != "" {
			return fmt.Errorf("-at centres the trace on a moment: it can't be combined with -from or -to")
		}
		if _, err := time.ParseDuration(*at); err == nil {
			return fmt.Errorf("-at takes a moment, not a time: write t=%s for a simulated time (-from and -to take durations)", *at)
		}
		r, err := moment.Resolve(b, *at, 0)
		if err != nil {
			return fmt.Errorf("-at: %w", err)
		}
		n := *around
		if n < 0 {
			n = 10
		}
		// The filters pick the events first, so -at X -kind fault -around 3
		// is the three fault events each side of X.
		var kept []bundle.Event
		for _, e := range evs {
			if wanted(e) {
				kept = append(kept, e)
			}
		}
		evs = kept
		step := eventOrStep(r)
		i := 0
		for i < len(evs) && evs[i].Step < step {
			i++
		}
		j := i // one past the moment's own step's events
		for j < len(evs) && evs[j].Step == step {
			j++
		}
		if i == j {
			note = fmt.Sprintf("step %d has no events of its own (the ones shown are the nearest)", step)
		}
		evs = evs[max(0, i-n):min(len(evs), j+n)]
	case *around >= 0:
		i := failureIndex(evs)
		evs = evs[max(0, i-*around):min(len(evs), i+*around+1)]
	}
	enc := json.NewEncoder(out)
	if note != "" && !*asJSON {
		fmt.Fprintf(out, "(%s)\n", note)
	}
	for _, e := range evs {
		if !wanted(e) {
			continue
		}
		if *asJSON {
			enc.Encode(e)
		} else {
			fmt.Fprintln(out, line(e))
		}
	}
	return nil
}

// eventOrStep is the step to look for a moment's events at: the step of
// the event an event moment is just after (so -from 'fault 4' starts at
// the fault event itself), else the moment's step.
func eventOrStep(r moment.Resolved) uint64 {
	if r.Event != 0 || r.After {
		return r.Event
	}
	return r.Step
}

// ---- diff ----

func diffCmd(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("diff", flag.ContinueOnError)
	around := fs.Int("around", 3, "events shown before and after the first divergence")
	pos, err := parse(fs, args, 2)
	if err != nil {
		return err
	}
	a, err := bundle.Read(pos[0])
	if err != nil {
		return err
	}
	b, err := bundle.Read(pos[1])
	if err != nil {
		return err
	}
	ma, mb := a.Manifest, b.Manifest
	same := true
	field := func(name, x, y string) {
		if x != y {
			same = false
			fmt.Fprintf(out, "%-12s %s\n%-12s %s\n", name+" A:", x, name+" B:", y)
		}
	}
	field("kit", ma.Kit, mb.Kit)
	field("go", ma.Go, mb.Go)
	field("platform", ma.GOOS+"/"+ma.GOARCH, mb.GOOS+"/"+mb.GOARCH)
	field("tags", ma.Tags, mb.Tags)
	field("test", ma.Package+" "+ma.Test, mb.Package+" "+mb.Test)
	field("path", ma.Path, mb.Path)
	field("fingerprint", ma.Fingerprint, mb.Fingerprint)
	field("settings", ma.Settings, mb.Settings)
	field("failure", ma.Failure.Kind+" "+ma.Failure.Check+": "+ma.Failure.Message, mb.Failure.Kind+" "+mb.Failure.Check+": "+mb.Failure.Message)
	fa, fb := map[string]bundle.Fault{}, map[string]bundle.Fault{}
	var names []string
	for _, f := range ma.Faults {
		fa[f.Name] = f
		names = append(names, f.Name)
	}
	for _, f := range mb.Faults {
		fb[f.Name] = f
		if _, ok := fa[f.Name]; !ok {
			names = append(names, f.Name)
		}
	}
	for _, n := range names {
		x, y := fa[n], fb[n]
		if x != y {
			same = false
			fmt.Fprintf(out, "fault %s: A %s, B %s\n", n, faultState(x), faultState(y))
		}
	}
	// The steps first: they are what the fingerprint hashes, and a
	// schedule can differ long before (or without) any logged event
	// ([diff-shows-the-step]).
	stepsSame := true
	if a.Steps != nil && b.Steps != nil {
		text, ok := bundle.FirstDifference(a.Steps, b.Steps)
		if !ok {
			stepsSame, same = false, false
			fmt.Fprintln(out, "steps:")
			fmt.Fprintln(out, text)
			if k := firstStep(a.Steps, b.Steps); k > 0 && *around > 0 {
				fmt.Fprintln(out, "  the steps before it, the same in both runs:")
				for j := max(0, k-*around); j < k; j++ {
					s := a.Steps[j]
					fmt.Fprintf(out, "    step %d at %v: %s, from %s\n", j+1, time.Duration(s.Time), s.Goroutine, s.Resume)
				}
			}
		}
	}
	key := func(e bundle.Event) string {
		return e.Kind + "\x00" + e.Host + "\x00" + e.Process + "\x00" + e.Goroutine + "\x00" + e.Msg
	}
	i := 0
	for i < len(a.Events) && i < len(b.Events) && key(a.Events[i]) == key(b.Events[i]) {
		i++
	}
	if i == len(a.Events) && i == len(b.Events) {
		switch {
		case same:
			fmt.Fprintln(out, "the bundles are the same run")
			return nil
		case !stepsSame:
			fmt.Fprintf(out, "events: every one of the %d logged events is the same; the runs differ in their steps (above)\n", i)
		case ma.Fingerprint != mb.Fingerprint && (a.Steps == nil || b.Steps == nil):
			fmt.Fprintf(out, "every one of the %d logged events is the same, but the fingerprints differ: the runs were scheduled differently at a step no event records, and a bundle written before dst-bundle/2.1 holds no step log to say where; write both again with this kit\n", i)
		default:
			fmt.Fprintf(out, "every one of the %d events is the same\n", i)
		}
		return errDiffer
	}
	fmt.Fprintf(out, "first divergence at event %d (step %s in A, %s in B):\n", i, stepAt(a.Events, i), stepAt(b.Events, i))
	for _, s := range []struct {
		name string
		evs  []bundle.Event
	}{{"A", a.Events}, {"B", b.Events}} {
		fmt.Fprintf(out, "%s:\n", s.name)
		for j := max(0, i-*around); j < min(len(s.evs), i+*around+1); j++ {
			mark := "  "
			if j == i {
				mark = "> "
			}
			fmt.Fprintln(out, mark+line(s.evs[j]))
		}
		if i >= len(s.evs) {
			fmt.Fprintln(out, "> (ends)")
		}
	}
	return errDiffer
}

// firstStep is the index of the first step at which a and b differ.
func firstStep(a, b []bundle.Step) int {
	i := 0
	for i < len(a) && i < len(b) && a[i] == b[i] {
		i++
	}
	return i
}

func faultState(f bundle.Fault) string {
	switch {
	case f.Name == "":
		return "absent"
	case !f.On:
		return "off"
	}
	return "on (" + f.Settings + ")"
}

func stepAt(evs []bundle.Event, i int) string {
	if i < len(evs) {
		return strconv.FormatUint(evs[i].Step, 10)
	}
	return "end"
}

// ---- replay ----

func replayCmd(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("replay", flag.ContinueOnError)
	dir := fs.String("dir", ".", "run go test from here (in the module that has the test)")
	dry := fs.Bool("n", false, "print the command, don't run it")
	pos, err := parse(fs, args, 1)
	if err != nil {
		return err
	}
	b, err := bundle.Read(pos[0])
	if err != nil {
		return err
	}
	m := b.Manifest
	for _, w := range mismatches(m) {
		fmt.Fprintln(out, "warning: "+w+": replay is exact only on the same ones (site/reference/compatibility.md)")
	}
	argv, err := splitCommand(m.Replay)
	if err != nil {
		return err
	}
	fmt.Fprintln(out, bundle.ReplayWithEnv(m.Env, m.Replay))
	if s := bundle.SetByHand(m.Env); s != "" {
		fmt.Fprintln(out, s)
	}
	again := bundle.GiveAgain(m.Withheld)
	if again != "" {
		fmt.Fprintln(out, again)
	}
	if *dry {
		return nil
	}
	if again != "" {
		return fmt.Errorf("not run: the run had %s, whose values the bundle doesn't hold: add them to the line above and run it", strings.Join(m.Withheld, ", "))
	}
	argv = noBundle(argv)
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = *dir
	var buf bytes.Buffer
	cmd.Stdout, cmd.Stderr = io.MultiWriter(out, &buf), io.MultiWriter(out, &buf)
	runErr := cmd.Run() // a failing seed fails its test: expected
	got := regexp.MustCompile(`(?m)trace: ([0-9a-f]{16})\s*$`).FindStringSubmatch(buf.String())
	switch {
	case got == nil && runErr != nil:
		return fmt.Errorf("%v (no trace line: did the test run?)", runErr)
	case got == nil:
		return errors.New("no trace line in the output: did the test run?")
	case got[1] != m.Fingerprint:
		return fmt.Errorf("the replay's fingerprint %s isn't the bundle's %s: it didn't replay the same run (the code changed?)", got[1], m.Fingerprint)
	}
	fmt.Fprintf(out, "replayed: fingerprint %s, as the bundle's\n", got[1])
	return nil
}

// noBundle is a replay command that writes no bundle: replaying a failing
// seed writes one, which would replace the one being replayed.
func noBundle(argv []string) []string {
	if argv[0] == "bazel" {
		return append(slices.Clone(argv), "--test_arg=-dst.bundle=off")
	}
	i := slices.Index(argv, "-args")
	if i < 0 {
		i = len(argv)
	}
	return slices.Insert(slices.Clone(argv), i, "-dst.bundle=off")
}

// mismatches are how this build differs from the bundle's (Go, platform,
// kit).
func mismatches(m bundle.Manifest) []string {
	var out []string
	if m.Go != runtime.Version() {
		out = append(out, "the bundle's Go is "+m.Go+", this dst's "+runtime.Version())
	}
	if m.GOARCH != runtime.GOARCH || m.GOOS != runtime.GOOS {
		out = append(out, "the bundle's platform is "+m.GOOS+"/"+m.GOARCH+", here "+runtime.GOOS+"/"+runtime.GOARCH)
	}
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "(devel)" && m.Kit != "(devel)" && bi.Main.Version != m.Kit {
		out = append(out, "the bundle's kit is "+m.Kit+", this dst's "+bi.Main.Version)
	}
	return out
}

// splitCommand splits a replay command into its words: spaces separate,
// single quotes group, and outside them a backslash takes the next
// character as it is (how a replay line writes a single quote inside a
// quoted path).
func splitCommand(s string) ([]string, error) {
	var out []string
	var cur strings.Builder
	in, any, esc := false, false, false
	for _, r := range s {
		switch {
		case esc:
			cur.WriteRune(r)
			esc, any = false, true
		case r == '\\' && !in:
			esc = true
		case r == '\'':
			in, any = !in, true
		case r == ' ' && !in:
			if any {
				out = append(out, cur.String())
				cur.Reset()
				any = false
			}
		default:
			cur.WriteRune(r)
			any = true
		}
	}
	if in {
		return nil, fmt.Errorf("unbalanced quote in %q", s)
	}
	if any {
		out = append(out, cur.String())
	}
	if len(out) == 0 {
		return nil, errors.New("the bundle has no replay command")
	}
	return out, nil
}

// ---- debug ----

// debugCommand is the dlv command that replays m's run and stops at step
// at ([breakat-stops-there]).
func debugCommand(m bundle.Manifest, at uint64) string {
	words, _ := splitCommand(m.Replay)
	var path, run, call string
	for i, w := range words {
		switch {
		case strings.HasPrefix(w, "-dst.run="):
			call = " " + w // the test's later call: one replay reaches one Run
		case strings.HasPrefix(w, "-dst.seed="), strings.HasPrefix(w, "-dst.path="):
			path = w
		case w == "-run" && i+1 < len(words):
			run = words[i+1]
		}
	}
	// The flags the replay needs beside its path: the kit's, -short and the
	// test's own, and the build's.
	var rest, build string
	if a, err := parseReplay(m); err == nil {
		for i := 0; i < len(a.test); i++ {
			switch w := a.test[i]; {
			case w == "-test.run":
				i++
			case strings.HasPrefix(w, "-dst.seed="), strings.HasPrefix(w, "-dst.path="), strings.HasPrefix(w, "-dst.run="):
			default:
				rest += " " + quoteIf(w)
			}
		}
		for _, w := range a.build {
			if w != "-tags" && !strings.HasPrefix(w, "-tags=") && w != m.Tags {
				if strings.Contains(w, " ") {
					w = "'" + w + "'" // as Delve splits --build-flags
				}
				build += " " + w
			}
		}
	}
	// The variables the run read, as the replay line has them:
	// without them a test that plants a bug or picks a configuration from
	// the environment plays another run, or skips.
	cmd := bundle.EnvPrefix(m.Env) + "dlv test " + m.Package
	// Delve builds with -gcflags=all=-N -l by default; -l (no inlining)
	// renames closures, so the line passes the debug build's flags (a
	// later -gcflags overrides Delve's) to agree with dst debug.
	flags := debugBuild
	if m.Tags != "" {
		flags = "-tags=" + m.Tags + " " + flags
	}
	if build != "" {
		flags = strings.TrimSpace(build) + " " + flags
	}
	cmd += " --build-flags='" + strings.ReplaceAll(flags, "'", `'\''`) + "'"
	return fmt.Sprintf("%s -- -test.run %s %s%s -dst.breakat=%d%s", cmd, quoteIf(run), quoteIf(path), call, at, rest)
}

func quoteIf(s string) string {
	if s == "" || strings.ContainsAny(s, "\"'# \t^$()*;&|<>\\!~{}[]?`") {
		return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
	}
	return s
}

// ---- timeline ----

// timelineCmd writes the bundle's timeline page (index.html) from its
// manifest and events, and prints its file:// URL; it opens nothing.
//
// With -serve it serves the page instead, on 127.0.0.1 and a free port,
// until interrupted: the page then has a step slider and a panel that
// shows dst explain at a step ([timeline-serves-explain]).
func timelineCmd(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("timeline", flag.ContinueOnError)
	serve := fs.Bool("serve", false, "serve the page on 127.0.0.1, with a step slider and dst explain at each step")
	dir := fs.String("dir", ".", "with -serve: build and run the test from here (in the module that has the test)")
	pos, err := parse(fs, args, 1)
	if err != nil {
		return err
	}
	b, err := bundle.Read(pos[0])
	if err != nil {
		return err
	}
	if *serve {
		abs, err := filepath.Abs(pos[0])
		if err != nil {
			return err
		}
		ln, err := listenLoopback()
		if err != nil {
			return err
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		fmt.Fprintf(out, "http://%s/\n", ln.Addr())
		if f, ok := out.(interface{ Sync() error }); ok {
			f.Sync()
		}
		return serveTimeline(ctx, ln, newTimelineServer(b, abs, *dir, os.Stderr))
	}
	p, err := filepath.Abs(filepath.Join(pos[0], "index.html"))
	if err != nil {
		return err
	}
	if err := os.WriteFile(p, htmlpage.Render(b), 0o644); err != nil {
		return err
	}
	fmt.Fprintln(out, "file://"+filepath.ToSlash(p))
	return nil
}
