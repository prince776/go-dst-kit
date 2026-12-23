// Package bundle is a failure bundle's format: what dsttest writes for a
// failing seed and the dst command reads. A bundle is a directory:
//
//   - manifest.json: the run (its path, seed and fingerprint, the failure,
//     the kit, Go and platform, its faults, settings and coverage).
//   - events.jsonl: one Event per line, in step order.
//   - timeline.json: the run's timeline entries.
//   - stacks.txt: the goroutines when the run failed.
//   - steps.tsv.gz: one Step per line, every step of the run (2.1 on;
//     absent in an older bundle): what the fingerprint hashes, so two
//     bundles whose fingerprints differ differ at a step.
//   - links.tsv.gz: one Link per line (a run with wakers across hosts;
//     absent in an older bundle): what woke each goroutine whose network
//     or disk call returned after it waited, keyed by the goroutine and
//     the step its call returned in.
//   - index.html: the timeline as a page (internal/bundle's HTML).
//
// The format is experimental. A reader accepts any "dst-bundle/2.x"
// (fields are only added within a major) and refuses another major. A
// value has one name across the bundle and -dst.json: "fingerprint",
// "sim_ns" (simulated time since the run's start), a failure's "message".
//
// Verified:
//   - [bundle-format] Read refuses another format major (ErrFormat) and
//     reads a later 2.x with fields it doesn't know.
//   - [steps-locate-difference] Two step logs that differ anywhere
//     (the scheduler's decisions, the code that ran, the random draws or
//     the time at a step, or their lengths) are reported as differing
//     at the first such step, never as the same. The goroutines woken
//     are compared as the names WokeNames reads, so a bundle of an
//     earlier release (space-separated) and one of this release (quoted)
//     of the same run are the same.
//   - [woke-names-read-back] WokeNames reads WokeText's field back as
//     the names written, whatever they hold (spaces, quotes, "+", "#"),
//     through a bundle's write and read; and reads an earlier release's
//     space-separated field as its names.
//   - [reset-named-once] A reset's cause names it once: "a reset of A ->
//     B", whether its What holds the ends (as the links write it) or the
//     unknown's phrase (an unknown reset the network's log made
//     "probably", in a bundle written before that was fixed).
//   - [call-reply-named] A goroutine woken by the goroutine a dst.Call to
//     a service host started ("serve NAME" on the service's host) says so:
//     "the reply to its call NAME".
//
// Depends on: std only
package bundle

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Format is the format this package writes.
const Format = "dst-bundle/2.1"

// major is the format family a reader accepts.
const major = "dst-bundle/2."

// Manifest describes the run.
type Manifest struct {
	Format string `json:"format"`
	Kit    string `json:"kit"` // go-dst-kit's module version ("(devel)" in its own tests)
	Go     string `json:"go"`
	GOOS   string `json:"goos"`
	GOARCH string `json:"goarch"`
	Tags   string `json:"tags,omitempty"` // the build's -tags

	Package string `json:"package"`
	Test    string `json:"test"`
	// Run is which call of Run, Sweep, Explore or Plants in the test made
	// the bundle, counted from 1 (0 in a bundle from before the field).
	Run         int    `json:"run,omitempty"`
	Path        string `json:"path"` // the run's Path ("seed" or "seed/forks...")
	Seed        uint64 `json:"seed"`
	Fingerprint string `json:"fingerprint"` // the trace's, %016x
	Replay      string `json:"replay"`      // the command that replays it
	// Env are the environment variables the test read in the failing
	// seed's replay, by name, and whether each was set when the seed
	// failed. Never a value: a value can be a secret, and bundles are
	// shared. A replay needs them as they were.
	Env []EnvVar `json:"env,omitempty"`
	// Withheld are the flags the run had that Replay leaves out, by name:
	// the test's own, and -ldflags. Their values can be secrets too, so
	// none is in any file of a bundle; whoever replays it gives them again
	// ([bundle-withholds-values]).
	//
	// Verified:
	//   - [bundle-withholds-values] No file of a bundle holds the value of
	//     a flag of the test's own, or of the build's -ldflags; the
	//     manifest names them, dst explain says to give them again, dst
	//     replay refuses to run without them, and the commands that run the
	//     test binary warn. The replay line printed to the terminal keeps
	//     the values; -dst and go test's other flags keep theirs in both.
	Withheld []string `json:"withheld,omitempty"`

	Failure Failure `json:"failure"`

	Steps    uint64            `json:"steps"`
	SimTime  int64             `json:"sim_ns"`
	Settings string            `json:"settings"`
	Faults   []Fault           `json:"faults"`
	Features map[string]bool   `json:"features,omitempty"`
	Devices  []string          `json:"devices,omitempty"`
	Coverage map[string]int    `json:"coverage,omitempty"`
	Hosts    []string          `json:"hosts"` // in creation order, the test's own node "test" first
	Extra    map[string]string `json:"extra,omitempty"`
}

// EnvVar is an environment variable's name and whether it was set.
type EnvVar struct {
	Name string `json:"name"`
	Set  bool   `json:"set"`
	// SetByTest says the test (or its program) set the variable itself,
	// before or inside the run: its value is the test's, so a replay needs
	// nothing from the environment for it and the commands never ask for
	// it. Names only, as ever.
	SetByTest bool `json:"set_by_test,omitempty"`
}

// EnvPrefix is the replay command's start for the variables that were set:
// NAME="${NAME?}" each. Their values are never recorded, so the line takes
// each from the shell it is pasted into, and the shell refuses to run it
// where one isn't set rather than replay another run. A variable the test
// sets itself is left out, as is a name no shell can assign (SetByHand
// names those).
func EnvPrefix(env []EnvVar) string {
	var b strings.Builder
	for _, e := range passed(env) {
		b.WriteString(e + `="${` + e + `?}" `)
	}
	return b.String()
}

// ReplayWithEnv is the replay command with the variables it needs: before
// a go test line EnvPrefix, in a bazel test line a --test_env=NAME each.
func ReplayWithEnv(env []EnvVar, replay string) string {
	rest, ok := strings.CutPrefix(replay, "bazel test ")
	if !ok {
		return EnvPrefix(env) + replay
	}
	cmd := "bazel test "
	for _, e := range passed(env) {
		cmd += "--test_env=" + e + " "
	}
	return cmd + rest
}

// passed are the names a replay takes from its shell.
func passed(env []EnvVar) []string {
	var out []string
	for _, e := range env {
		if e.Set && !e.SetByTest && shellName.MatchString(e.Name) {
			out = append(out, e.Name)
		}
	}
	return out
}

// SetByHand names the variables a replay needs that its line can't carry,
// as no shell can assign them, "" for none.
func SetByHand(env []EnvVar) string {
	var names []string
	for _, e := range env {
		if e.Set && !e.SetByTest && !shellName.MatchString(e.Name) {
			names = append(names, strconv.Quote(e.Name))
		}
	}
	if len(names) == 0 {
		return ""
	}
	return "the run also read " + strings.Join(names, ", ") + ", which no shell can assign, so the replay line lacks it: set it as it was, with env(1)"
}

var shellName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// GiveAgain says to add the flags a replay line leaves out
// (Manifest.Withheld), "" for none.
func GiveAgain(withheld []string) string {
	if len(withheld) == 0 {
		return ""
	}
	var add []string
	for _, n := range withheld {
		where := "after -args"
		if n == "-ldflags" {
			where = "before -run"
		}
		add = append(add, n+"=... "+where)
	}
	return "give again what the bundle records by name only: add " + strings.Join(add, ", ") + " (under Bazel, as --test_arg)"
}

// Failure is what failed.
type Failure struct {
	Message string `json:"message"` // the error, as the report prints it
	// Kind is the failure's kind: "always", "final" (a check: Check names
	// it), "stuck", "unfinished", "deadlock", "escape", "panic", "race",
	// "ended" (the process ended), "misuse", "limit", "lockorder"
	// (lock-order detection found inversions), or "fail" (Fail, Failf,
	// and any other error).
	Kind  string `json:"kind"`
	Check string `json:"check,omitempty"` // the check's name (Always, Final)
	Site  string `json:"site,omitempty"`  // the check's file:line (Always, Final)
	// Task is the goroutine that took the failing step ("host/name#id"),
	// and Resumed the code site it resumed at ("pkg.func:line"): the code
	// that ran in that step starts there.
	Task    string `json:"task,omitempty"`
	Resumed string `json:"resumed,omitempty"`
	// ResumedAt is Resumed's file and line ("/path/x.go:12"), when known.
	ResumedAt string `json:"resumed_at,omitempty"`
	Step      uint64 `json:"step"`   // the step it failed at
	Time      int64  `json:"sim_ns"` // and when, in simulated time since the run's start
	// Stuck are the goroutines a "stuck" failure names, as it names them.
	Stuck []Waiting `json:"stuck,omitempty"`
}

// Waiting is a goroutine that never finished: its task ("host/name#id",
// as Failure.Task) and what it waits on.
type Waiting struct {
	Task string `json:"task"`
	On   string `json:"on"`
}

// Fault is one enabled fault: on, with its settings, or off.
type Fault struct {
	Name     string `json:"name"`
	On       bool   `json:"on"`
	Settings string `json:"settings,omitempty"`
}

// Event is one thing the run logged.
// SplitTask splits a task as Failure.Task names it ("host/name#id", or
// "name#id" in a run of one machine) into its host and goroutine name.
func SplitTask(task string) (host, name string) {
	name, _, _ = strings.Cut(task, "#")
	if h, n, ok := strings.Cut(name, "/"); ok {
		return h, n
	}
	return "", name
}

type Event struct {
	Step      uint64 `json:"step"`
	Time      int64  `json:"sim_ns"`
	Host      string `json:"host,omitempty"`
	Process   string `json:"process,omitempty"`
	Goroutine string `json:"goroutine,omitempty"`
	// Kind is "sched", "fault", "disk", "net", "point", "mark" (a marker
	// reached: Attrs name, count), "watch" (a watch's change: Attrs
	// name, old, new, whole), "check" (the failure), or "user" (w.Logf,
	// h.Logf, and the runner's other notes).
	Kind  string            `json:"kind"`
	Msg   string            `json:"msg"`
	Attrs map[string]string `json:"attrs,omitempty"`
}

// Entry is one timeline entry. N is its fault event's number; Call, when
// a per-call fault began it (a power loss inside an I/O call), that call
// fault's number (the moment "fault cN"); a bundle written before has
// none, and reads with 0.
type Entry struct {
	N      int    `json:"n,omitempty"`
	Call   int    `json:"call,omitempty"`
	Fault  string `json:"fault,omitempty"`
	What   string `json:"what"`
	Target string `json:"target"`
	From   int64  `json:"from_ns"`
	To     int64  `json:"to_ns"` // From for an instant; -1 while open at the end
}

// Bundle is a bundle's content.
type Bundle struct {
	Manifest Manifest
	Events   []Event
	Timeline []Entry
	Stacks   string
	Steps    []Step // nil in a bundle written before 2.1
	// Links are the causes of the goroutines' network and disk wakes, from
	// links.tsv.gz: nil in a bundle written before wakers across hosts (or
	// whose rerun with links didn't reproduce: Manifest.Extra["links"]
	// says so), empty when the run had none.
	Links []Link
}

// Step is one step of a run, the Nth in its log: when it ran, the
// goroutine that took it and the site it resumed at, the site the
// goroutine before it handed off at and the object it was at there (a
// lock or channel, "dst.Mutex#3", numbered as the run first met it; ""
// if none), the goroutines made runnable since
// the step before (in order, "+" before one started: WokeText's form,
// read with WokeNames; a bundle an earlier release wrote has them
// space-separated), and hashes of the scheduler's decisions (the fingerprint so far) and
// of every random stream's state.
type Step struct {
	Time      int64 // sim_ns
	Goroutine string
	Resume    string
	Handoff   string
	On        string
	Woke      string
	// WokeHow is how each of Woke's names became runnable, a letter each
	// in their order (sched.WakeLetter: 't' the step before's goroutine,
	// '+' started, 'z' its own Sleep's timer, 'y' a Yield's release, 'c' a
	// callback: another timer, a device's delivery, a deadline); "" in a
	// bundle written before it (steps.tsv.gz's optional ninth column).
	// WokeKind reads it.
	WokeHow string
	Hash    uint64
	Streams uint64
}

// WokeKind is how task (a name Woke lists, "+" or not) became runnable
// before this step: "task" (the step before's goroutine woke it), "spawn",
// "timer" (its own Sleep's), "spinner", "callback" (a timer or a device's
// delivery the loop ran after the step before: that goroutine didn't wake
// it), or "" when the bundle doesn't say (an earlier one) or task isn't
// listed ([woke-how-recorded]).
func (s Step) WokeKind(task string) string {
	task = strings.TrimPrefix(task, "+")
	for i, n := range WokeNames(s.Woke) {
		if strings.TrimPrefix(n, "+") != task || i >= len(s.WokeHow) {
			continue
		}
		switch s.WokeHow[i] {
		case 't':
			return "task"
		case '+':
			return "spawn"
		case 'z':
			return "timer"
		case 'y':
			return "spinner"
		case 'c':
			return "callback"
		}
	}
	return ""
}

// Write writes b to dir (created), with html as index.html when not nil.
func Write(dir string, b *Bundle, html []byte) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	b.Manifest.Format = Format
	m, err := json.MarshalIndent(b.Manifest, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), append(m, '\n'), 0o644); err != nil {
		return err
	}
	var ev strings.Builder
	enc := json.NewEncoder(&ev)
	for _, e := range b.Events {
		if err := enc.Encode(e); err != nil {
			return err
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "events.jsonl"), []byte(ev.String()), 0o644); err != nil {
		return err
	}
	tl, err := json.MarshalIndent(b.Timeline, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "timeline.json"), append(tl, '\n'), 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "stacks.txt"), []byte(b.Stacks), 0o644); err != nil {
		return err
	}
	if b.Steps != nil {
		if err := writeSteps(filepath.Join(dir, "steps.tsv.gz"), b.Steps); err != nil {
			return err
		}
	}
	if b.Links != nil {
		if err := writeLinks(filepath.Join(dir, "links.tsv.gz"), b.Links); err != nil {
			return err
		}
	}
	if html != nil {
		return os.WriteFile(filepath.Join(dir, "index.html"), html, 0o644)
	}
	return nil
}

// ErrFormat is a bundle of another format major.
var ErrFormat = errors.New("bundle: not a dst-bundle/2 bundle")

// Read reads the bundle in dir.
func Read(dir string) (*Bundle, error) {
	b := &Bundle{}
	m, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(m, &b.Manifest); err != nil {
		return nil, fmt.Errorf("bundle: %s: manifest.json: %v", dir, err)
	}
	if !strings.HasPrefix(b.Manifest.Format, major) {
		return nil, fmt.Errorf("%w: %s is %q (this dst reads %s*; use the dst of the kit that wrote it)", ErrFormat, dir, b.Manifest.Format, major)
	}
	f, err := os.Open(filepath.Join(dir, "events.jsonl"))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for n := 1; sc.Scan(); n++ {
		var e Event
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			return nil, fmt.Errorf("bundle: %s: events.jsonl:%d: %v", dir, n, err)
		}
		b.Events = append(b.Events, e)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if tl, err := os.ReadFile(filepath.Join(dir, "timeline.json")); err == nil {
		if err := json.Unmarshal(tl, &b.Timeline); err != nil {
			return nil, fmt.Errorf("bundle: %s: timeline.json: %v", dir, err)
		}
	}
	if st, err := os.ReadFile(filepath.Join(dir, "stacks.txt")); err == nil {
		b.Stacks = string(st)
	}
	if z, err := os.ReadFile(filepath.Join(dir, "steps.tsv.gz")); err == nil {
		if b.Steps, err = readSteps(z); err != nil {
			return nil, fmt.Errorf("bundle: %s: steps.tsv.gz: %v", dir, err)
		}
	}
	if z, err := os.ReadFile(filepath.Join(dir, "links.tsv.gz")); err == nil {
		if b.Links, err = readLinks(z); err != nil {
			return nil, fmt.Errorf("bundle: %s: links.tsv.gz: %v", dir, err)
		}
	}
	return b, nil
}

// WokeText is a step's Woke field for names, the goroutines woken in
// order, each a Task.String with "+" before one started: each name
// quoted as Go quotes a string, "+" outside the quotes, space-separated
// (`"h/g#3" +"h/serve a.b#4"`), since a name may hold spaces.
func WokeText(names []string) string {
	var b strings.Builder
	for i, n := range names {
		if i > 0 {
			b.WriteByte(' ')
		}
		if rest, ok := strings.CutPrefix(n, "+"); ok {
			b.WriteByte('+')
			n = rest
		}
		b.WriteString(strconv.Quote(n))
	}
	return b.String()
}

// WokeNames is the names a Woke field lists, "+" kept before a started
// one: WokeText's form, or the space-separated form of a bundle an
// earlier release wrote (where a name holding a space reads as two).
func WokeNames(woke string) []string {
	if woke == "" {
		return nil
	}
	var out []string
	rest := woke
	for rest != "" {
		plus := ""
		if r, ok := strings.CutPrefix(rest, "+"); ok {
			plus, rest = "+", r
		}
		q, err := strconv.QuotedPrefix(rest)
		if err != nil {
			return strings.Fields(woke) // an earlier release's form
		}
		n, _ := strconv.Unquote(q)
		out = append(out, plus+n)
		rest = strings.TrimPrefix(rest[len(q):], " ")
	}
	return out
}

// writeSteps writes steps to file, gzipped, a tab-separated line each:
// sim_ns, goroutine, resume site, handoff site, hash, streams (hex),
// the goroutines woken, the handoff's object.
func writeSteps(file string, steps []Step) error {
	var buf bytes.Buffer
	z := gzip.NewWriter(&buf)
	w := bufio.NewWriter(z)
	clean := strings.NewReplacer("\t", " ", "\n", " ")
	for _, s := range steps {
		fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%x\t%x\t%s\t%s", s.Time, clean.Replace(s.Goroutine), clean.Replace(s.Resume), clean.Replace(s.Handoff), s.Hash, s.Streams, clean.Replace(s.Woke), clean.Replace(s.On))
		if s.WokeHow != "" { // a ninth column, optional: an earlier reader takes eight
			fmt.Fprintf(w, "\t%s", clean.Replace(s.WokeHow))
		}
		w.WriteByte('\n')
	}
	if err := w.Flush(); err != nil {
		return err
	}
	if err := z.Close(); err != nil {
		return err
	}
	return os.WriteFile(file, buf.Bytes(), 0o644)
}

func readSteps(data []byte) ([]Step, error) {
	z, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	raw, err := io.ReadAll(io.LimitReader(z, 1<<34))
	if err != nil {
		return nil, err
	}
	steps := []Step{}
	for n, line := range strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n") {
		if line == "" {
			continue
		}
		f := strings.Split(line, "\t")
		if len(f) < 8 {
			return nil, fmt.Errorf("line %d: %d fields, want 8", n+1, len(f))
		}
		t, e1 := strconv.ParseInt(f[0], 10, 64)
		h, e2 := strconv.ParseUint(f[4], 16, 64)
		st, e3 := strconv.ParseUint(f[5], 16, 64)
		if err := errors.Join(e1, e2, e3); err != nil {
			return nil, fmt.Errorf("line %d: %v", n+1, err)
		}
		s := Step{Time: t, Goroutine: f[1], Resume: f[2], Handoff: f[3], Hash: h, Streams: st, Woke: f[6], On: f[7]}
		if len(f) > 8 {
			s.WokeHow = f[8]
		}
		steps = append(steps, s)
	}
	return steps, nil
}

// sameStep reports whether a and b are the same step: every field equal,
// the woken goroutines as names (sameWoke).
func sameStep(a, b Step) bool {
	wa, wb := a.Woke, b.Woke
	a.Woke, b.Woke = "", ""
	if a.WokeHow == "" || b.WokeHow == "" { // an earlier bundle has none: not a difference
		a.WokeHow, b.WokeHow = "", ""
	}
	return a == b && sameWoke(wa, wb)
}

// sameWoke reports whether two Woke fields list the same names in the
// same order, whichever form each was written in (WokeText's quoted one,
// or an earlier release's space-separated one).
func sameWoke(a, b string) bool {
	return a == b || slices.Equal(WokeNames(a), WokeNames(b))
}

// FirstDifference describes the first step at which step logs a and b
// differ, as the runner reports a nondeterministic seed: the step, what
// differs there (the scheduler's decisions, the code that ran, the
// random draws, the time, the goroutines woken before it), and in each
// run the goroutine that took it and the code that ran just before it
// (the goroutine before, from the site it resumed at to the site it
// handed off at, and what it woke). same is true, and the text empty,
// only if the logs are equal ([steps-locate-difference]): equal field by
// field, the woken goroutines as the names they list (sameWoke).
func FirstDifference(a, b []Step) (text string, same bool) {
	n := min(len(a), len(b))
	i := 0
	for i < n && sameStep(a[i], b[i]) {
		i++
	}
	if i == n {
		if len(a) == len(b) {
			return "", true
		}
		return fmt.Sprintf("  the runs agree for %d steps; one then ends (%d vs %d steps)", n, len(a), len(b)), false
	}
	side := func(name string, l []Step) string {
		r := l[i]
		prev := "the run's start"
		if i > 0 {
			prev = fmt.Sprintf("%s, from %s to %s", l[i-1].Goroutine, l[i-1].Resume, r.Handoff)
			if r.On != "" {
				prev += " (on " + r.On + ")"
			}
		}
		if r.Woke != "" {
			prev += ", waking " + strings.Join(WokeNames(r.Woke), ", ")
		}
		return fmt.Sprintf("    run %s at %v: ran %s (resuming at %s); before it: %s", name, time.Duration(r.Time), r.Goroutine, r.Resume, prev)
	}
	var what []string
	if a[i].Hash != b[i].Hash {
		what = append(what, "the scheduling decisions")
	}
	if a[i].Goroutine != b[i].Goroutine || a[i].Resume != b[i].Resume || a[i].Handoff != b[i].Handoff {
		what = append(what, "the code that ran")
	}
	if a[i].On != b[i].On {
		what = append(what, "the object it waited at (another lock or channel at the same code: a map's order?)")
	}
	if !sameWoke(a[i].Woke, b[i].Woke) {
		what = append(what, "the goroutines woken before it (or their order)")
	}
	if a[i].Streams != b[i].Streams {
		what = append(what, "the random draws")
	}
	if a[i].Time != b[i].Time {
		what = append(what, "the time")
	}
	return fmt.Sprintf("  first difference at step %d, in %s (the code just before it decided something the seed didn't):\n%s\n%s", i+1, strings.Join(what, ", "), side("A", a), side("B", b)), false
}

// Text is the event's message as a line shows it beside its kind: the
// prefix that only repeats the kind ("network: " under net, "mark: " under
// mark, "watch: " under watch) is left off.
func (e Event) Text() string {
	switch e.Kind {
	case "net":
		return strings.TrimPrefix(e.Msg, "network: ")
	case "mark":
		return strings.TrimPrefix(e.Msg, "mark: ")
	case "watch":
		return strings.TrimPrefix(e.Msg, "watch: ")
	}
	return e.Msg
}

// Kind classifies a runner log line by its prefix (the message without
// its time).
func Kind(msg string) string {
	switch {
	case strings.HasPrefix(msg, "inject: "), strings.HasPrefix(msg, "group "):
		return "fault"
	case strings.HasPrefix(msg, "network: "):
		return "net"
	case strings.HasPrefix(msg, "disk "), strings.HasPrefix(msg, "power loss at disk "):
		return "disk"
	case strings.HasPrefix(msg, "fault point "):
		return "point"
	case strings.HasPrefix(msg, "mark: "):
		return "mark"
	case strings.HasPrefix(msg, "watch: "):
		return "watch"
	case strings.HasPrefix(msg, "spawn "), strings.HasPrefix(msg, "kill "), strings.HasPrefix(msg, "restart "),
		strings.HasPrefix(msg, "pause "), strings.HasPrefix(msg, "resume "), strings.HasPrefix(msg, "goroutine "),
		strings.HasPrefix(msg, "host "), strings.HasPrefix(msg, "fork "):
		return "sched"
	}
	return "user"
}
