package dsttest

import (
	"bytes"
	"encoding/gob"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/prince776/go-dst-kit/internal/lockdep"
	"github.com/prince776/go-dst-kit/internal/sched"
)

// The records a run's request and result travel in, between the
// coordinator and whoever runs it (a worker process, or this one: both go
// through them, so a Result never depends on where it ran).

// want is what a request asks for besides the Result.
type want int

const (
	wantResult want = iota
	wantSteps       // the step log too (pinpoint); with a BundleDir, the run's bundle too, whatever its fingerprint
	wantBundle      // a bundle, written to the request's directory
)

// variant changes a run's options for one request: the faults switched
// off (fault.Mix.Off) and, if not 0, the fault phase. What a shrinker
// varies; a worker applies it to its own copy of the options (options
// hold functions, so they don't travel).
type variant struct {
	Off        []string
	FaultPhase time.Duration
	// RunnableFrom..RunnableTo: the steps a recording run lists the
	// goroutines that could take (dst why's swaps); 0: none.
	RunnableFrom, RunnableTo uint64 `json:",omitempty"`
	// CallLog keeps the run's Result.CallLog (dst why's seed run and its
	// recording run: the others' lists aren't read, [why-calllog-when-needed]).
	CallLog bool `json:",omitempty"`
}

func (v variant) apply(o Options) Options {
	o.runnableFrom, o.runnableTo = v.RunnableFrom, v.RunnableTo
	o.callLog = o.callLog || v.CallLog
	if len(v.Off) > 0 {
		o.Faults = o.Faults.Off(v.Off...)
	}
	if v.FaultPhase != 0 {
		o.FaultPhase = v.FaultPhase
	}
	return o
}

type request struct {
	Path      string // Path.String
	Want      want
	BundleDir string // wantBundle: where
	Test      string // wantBundle: the test's name, for the bundle
	Call      int    // wantBundle: which Run call of the test it is (calls.go)
	// Fingerprint is the run being bundled's: a rerun that doesn't
	// reproduce it writes no bundle.
	Fingerprint uint64
	Variant     variant
	Pairs       bool // record interleaving pairs (exploring)
	// Race is, for wantBundle, the report of the race detection that
	// alone failed the run (a RaceError with no failure of the seed's
	// own): the recording rerun's races are no verdict (they would be the
	// same reports, read twice), so the bundle records this failure
	// ([race-bundle-failure]).
	Race string
}

type resultRecord struct {
	// The coordinator's, never sent: a run ended with its worker at the
	// deadline without having hung (runner.outOfTime), after ran.
	unfinished bool
	ran        time.Duration

	R       Result        // its Err, Notes and unexported fields nil: they travel below
	Run     runRecord     // R's unexported fields, but firstProgress
	UAC     uacStats      // R's use-after-close record (its unexported field doesn't cross JSON)
	Leaks   leakStats     // R's leak-detection numbers (its unexported field doesn't cross JSON)
	Lockdep lockdep.Stats // R's lockdep numbers (its unexported field doesn't cross JSON)
	Race    raceStats     // R's race-detection numbers (its unexported field doesn't cross JSON)
	Stale   []string      // R's stale excuse entries (its unexported lockdepStale)
	Used    []string      // R's used excuse entries (its unexported lockdepUsed)
	Error   *errRecord
	Notes   []noteRecord       // R.Notes, each value gob-encoded (its type kept)
	Prog    []progressRecord   // R.firstProgress (a map JSON can't key)
	Checks  []string           // the Always and Final checks the harness registered
	Steps   []sched.StepRecord // wantSteps
	Sites   map[uint64]string  // wantSteps: the names of the sites in Steps (names are per process)
	Bundle  string             // wantBundle: why there is none ("" when written)
	Log     string             // a replay's -dst.v event log, run in a worker (race detection)
}

// errRecord is an error: the kit's own types by their fields, any other
// by its text. Text is the error's whole text; when the kit's error was
// wrapped, it is the wrapper's.
type errRecord struct {
	Type  string // "" for an error of the program's own
	Text  string
	Name  string   // InvariantError, FinalError
	Inner string   // their Err
	Stuck []string // StuckError
	Slow  []string
	Msg   string // EscapeError, DeadlockError
	Stack string // EscapeError, PanicError
	Task  string // PanicError
	Value string // PanicError: the value, printed
	Warn  Warning
	How   string        // EndedError
	Out   string        // EndedError's Output, RaceError's Report
	Seed  uint64        // EndedError, RaceError
	Ran   time.Duration // EndedError
	Heap  bool          // LimitError: the heap limit's
	// Findings are a joined failure's detectors' parts, innermost
	// first (findings.go): the seed's own failure decided the Type above
	// (or, when it had none, the innermost detector's findings did, and
	// they are the Type's and Msg), and its text (Text) ends with each
	// detector's findings after its join text -- this field carries the
	// rest so the decode rejoins them, each with its error type kept, as
	// in-process ([leaks-joins-seed-failure],
	// [lockdep-joins-seed-failure], [findings-join-in-order]).
	Findings []findingPart
}

func encodeErr(err error) *errRecord {
	if err == nil {
		return nil
	}
	r := &errRecord{Text: err.Error()}
	var (
		inv   *InvariantError
		fin   *FinalError
		stuck *StuckError
		esc   *EscapeError
		stall *StallError
		dl    *DeadlockError
		pe    *PanicError
		end   *EndedError
		mis   *MisuseError
		lim   *LimitError
		race  *RaceError
	)
	parts, own := peelFindings(err)
	hasRace := errors.As(err, &race)
	switch {
	case errors.As(err, &inv):
		r.Type, r.Name, r.Inner = "invariant", inv.Name, errString(inv.Err)
	case errors.As(err, &fin):
		r.Type, r.Name, r.Inner = "final", fin.Name, errString(fin.Err)
	case errors.As(err, &stuck):
		r.Type, r.Stuck, r.Slow = "stuck", stuck.Stuck, stuck.Slow
	case errors.As(err, &esc):
		r.Type, r.Msg, r.Stack = "escape", esc.Message, esc.Stack
	case errors.As(err, &stall):
		r.Type, r.Warn = "stall", stall.Warning
	case errors.As(err, &dl):
		r.Type, r.Msg = "deadlock", dl.Message
	case errors.As(err, &pe):
		r.Type, r.Task, r.Value, r.Stack = "panic", pe.Task, fmt.Sprint(pe.Value), pe.Stack
	case errors.As(err, &end):
		r.Type, r.Seed, r.How, r.Out, r.Ran = "ended", end.Seed, end.How, end.Output, end.ran
	case errors.As(err, &mis):
		r.Type, r.Msg, r.Stack = "misuse", mis.Message, mis.Stack
	case errors.As(err, &lim):
		r.Type, r.Msg, r.Heap = "limit", lim.Message, lim.heap
	case hasRace && !race.filtered: // made in the test's process: it crosses to a later run's workers
		r.Type, r.Seed, r.Out = "race", race.Seed, race.Report
	case len(parts) > 0 && own == nil: // last: a joined error's real failure (an earlier case) decides the Type; Text keeps both
		// A typed real failure matched an earlier case (errors.As reaches
		// it through Unwrap); one with no type of its own (h.Fail's plain
		// error) leaves the record untyped -- the wire returns its text,
		// and the kind stays "fail", as in the worker's own process.
		r.Type, r.Msg = findingsKind(parts), parts[len(parts)-1].Message
	}
	if hasRace && race.filtered {
		r.Seed = race.Seed // race detection's findings: the seed, for the decode
	}
	if len(parts) > 0 && r.Type != "race" {
		// A joined failure: the seed's own failure decided the Type (an
		// earlier case, or none), so the findings' parts would be lost
		// with it -- they travel in their own field, innermost first
		// (the findings alone's innermost are the Type's), and the decode
		// rejoins them with their error types kept.
		inner := parts
		if own == nil {
			inner = parts[:len(parts)-1]
		}
		for i := len(inner) - 1; i >= 0; i-- {
			r.Findings = append(r.Findings, inner[i])
		}
	}
	return r
}

// findingsText is the text the joined findings add after the failure's,
// innermost first, as the errors' own Error methods put it.
func (r *errRecord) findingsText() string {
	var b strings.Builder
	for _, f := range r.Findings {
		b.WriteString(joinsOf(f.Kind) + f.Message)
	}
	return b.String()
}

func (r *errRecord) decode() error {
	if r == nil {
		return nil
	}
	var kit error
	switch r.Type {
	case "invariant":
		kit = &InvariantError{Name: r.Name, Err: textError(r.Inner)}
	case "final":
		kit = &FinalError{Name: r.Name, Err: textError(r.Inner)}
	case "stuck":
		kit = &StuckError{Stuck: r.Stuck, Slow: r.Slow}
	case "escape":
		kit = &EscapeError{Message: r.Msg, Stack: r.Stack}
	case "stall":
		kit = &StallError{Warning: r.Warn}
	case "deadlock":
		kit = &DeadlockError{Message: r.Msg}
	case "panic":
		kit = &PanicError{Task: r.Task, Value: r.Value, Stack: r.Stack}
	case "ended":
		kit = &EndedError{Seed: r.Seed, How: r.How, Output: r.Out, ran: r.Ran}
	case "misuse":
		kit = &MisuseError{Message: r.Msg, Stack: r.Stack}
	case "limit":
		kit = &LimitError{Message: r.Msg, heap: r.Heap}
	case "race":
		if r.Out == "" && r.Msg != "" { // race detection's findings alone
			kit = &RaceError{Seed: r.Seed, Report: r.Msg, filtered: true}
		} else {
			kit = &RaceError{Seed: r.Seed, Report: r.Out}
		}
	case "leak":
		kit = &LeakError{Message: r.Msg}
	case "lockorder":
		kit = &LockOrderError{Message: r.Msg}
	default:
		if len(r.Findings) == 0 {
			return textError(r.Text)
		}
		// A joined failure whose real failure had no typed case (h.Fail's
		// plain error, say): the text without the findings' part is the
		// real failure's.
		kit = textError(strings.TrimSuffix(r.Text, r.findingsText()))
	}
	if len(r.Findings) > 0 {
		// The joined failure: kit is the seed's own failure, rejoined with
		// the findings' parts so errors.As finds each after the round trip
		// as in-process, and the text is the whole error's.
		inner := strings.TrimSuffix(r.Text, r.findingsText())
		if kit.Error() != inner {
			// The real failure's text is not its type's fields alone (a
			// wrapper's text around it): keep it whole under the type.
			kit = &wrapped{text: inner, err: kit}
		}
		for _, f := range r.Findings {
			kit = joinFinding(kit, f.Kind, f.Message)
		}
		if re, ok := kit.(*RaceError); ok && re.filtered {
			re.Seed = r.Seed
		}
		return kit
	}
	if kit.Error() == r.Text {
		return kit
	}
	return &wrapped{text: r.Text, err: kit}
}

// textError is an error that crossed a process: its text (and so its
// Signature) is kept, its type isn't.
type textError string

func (e textError) Error() string { return string(e) }

// wrapped is a kit error that was wrapped in the program's: the
// wrapper's text, and the kit's error for errors.As.
type wrapped struct {
	text string
	err  error
}

func (w *wrapped) Error() string { return w.text }
func (w *wrapped) Unwrap() error { return w.err }

// The records are JSON (encoding/json keeps what it learns of a type for
// the process; a gob stream per record would learn every type again),
// but for a note's value, which is gob, so its type crosses too.

type noteRecord struct {
	Key   string
	Value []byte // gob of a noteBox
}

type progressRecord struct {
	Level levelMark
	Step  uint64
}

func encodeRequest(q request) []byte {
	b, err := json.Marshal(q)
	if err != nil {
		panic("dsttest: encoding a request: " + err.Error())
	}
	return b
}

func decodeRequest(body []byte) (request, error) {
	var q request
	err := json.Unmarshal(body, &q)
	return q, err
}

// runRecord is a Result's unexported fields, which JSON doesn't carry:
// what exploration and the determinism check read across the pipe.
type runRecord struct {
	Checkpoints []uint64
	Expect      []string
	Forked      int
	ForkSteps   []uint64
	Marks       map[string]uint64
	Pairs       map[uint64]uint64
	States      map[uint64]uint64
	Via         string
	Downed      []string
	Detection   []string
	Watches     []string // watchProblems
	Unfired     []string
}

func encodeResult(rr resultRecord) []byte {
	r := &rr.R
	rr.Run = runRecord{r.checkpoints, r.expect, r.forked, r.forkSteps, r.firstMarks, r.firstPairs, r.firstStates, r.via, r.downed, r.detection, r.watchProblems, r.unfired}
	rr.Leaks, rr.UAC = r.leaks, r.uac
	rr.Lockdep = r.lockdep
	rr.Race = r.race
	rr.Stale = r.lockdepStale
	rr.Used = r.lockdepUsed
	rr.Error = encodeErr(rr.R.Err)
	rr.R.Err = nil
	for _, n := range rr.R.Notes {
		var b bytes.Buffer
		if err := gob.NewEncoder(&b).Encode(&noteBox{V: n.Value}); err != nil {
			panic("dsttest: encoding a note: " + err.Error()) // Note checked it
		}
		rr.Notes = append(rr.Notes, noteRecord{n.Key, b.Bytes()})
	}
	rr.R.Notes = nil
	for l, step := range rr.R.firstProgress {
		rr.Prog = append(rr.Prog, progressRecord{l, step})
	}
	rr.R.firstProgress = nil
	b, err := json.Marshal(rr)
	if err != nil {
		panic("dsttest: encoding a result: " + err.Error())
	}
	return b
}

func decodeResult(body []byte) (resultRecord, error) {
	var rr resultRecord
	if err := json.Unmarshal(body, &rr); err != nil {
		return rr, err
	}
	rr.R.Err = rr.Error.decode()
	r, x := &rr.R, rr.Run
	r.lockdep = rr.Lockdep
	r.race = rr.Race
	r.lockdepStale = rr.Stale
	r.lockdepUsed = rr.Used
	r.checkpoints, r.expect, r.forked, r.forkSteps, r.firstMarks, r.firstPairs, r.firstStates, r.via, r.downed = x.Checkpoints, x.Expect, x.Forked, x.ForkSteps, x.Marks, x.Pairs, x.States, x.Via, x.Downed
	r.unfired = x.Unfired
	r.detection, r.leaks, r.uac, r.watchProblems = x.Detection, rr.Leaks, rr.UAC, x.Watches
	rr.R.stepLog, rr.R.checks, rr.R.sites = rr.Steps, rr.Checks, rr.Sites
	for _, n := range rr.Notes {
		var box noteBox
		if err := gob.NewDecoder(bytes.NewReader(n.Value)).Decode(&box); err != nil {
			return rr, fmt.Errorf("a note %q: %v", n.Key, err)
		}
		rr.R.Notes = append(rr.R.Notes, Note{Key: n.Key, Value: box.V})
	}
	if rr.Prog != nil {
		rr.R.firstProgress = map[levelMark]uint64{}
		for _, p := range rr.Prog {
			rr.R.firstProgress[p.Level] = p.Step
		}
	}
	return rr, nil
}

// DeadlockError fails a run whose goroutines are all blocked on the World
// with nothing left to wake them.
type DeadlockError struct{ Message string }

func (e *DeadlockError) Error() string { return e.Message }

// PanicError fails a run whose goroutine panicked (and the panic didn't
// kill its process: OnPanic). Value is the panic's value, printed, once
// the Result has crossed from where it ran.
type PanicError struct {
	Task  string
	Value any
	Stack string
}

func (e *PanicError) Error() string {
	return fmt.Sprintf("goroutine %s panicked: %v\n%s", e.Task, e.Value, e.Stack)
}

// MisuseError fails a run that used the World wrongly: a World operation
// from a goroutine the World didn't start (a raw go statement, the test's
// own goroutine), or from a crash hook that may only release state.
// Stack is where.
type MisuseError struct {
	Message string
	Stack   string
}

func (e *MisuseError) Error() string { return e.Message + "\n" + e.Stack }

// LimitError fails a run past its limits (Options.MaxSteps, or the
// simulated time's): it didn't finish. A run whose heap grew past its
// worker's heap limit ([heap-limit]) fails with one too, its message
// starting "heap:".
type LimitError struct {
	Message string
	// heap marks the heap limit's: the machine decides it, not the seed.
	heap bool
}

func (e *LimitError) Error() string { return e.Message }

// EndedError fails a seed whose run ended the worker process it ran in:
// os.Exit (os.Exit(0) too), log.Fatal, or a fatal runtime error (stack
// overflow, out of memory, concurrent map writes, a signal), or that hung
// until its worker's timeout ended it (the error says "hung"). How is the
// process's end, Output what it printed from the run's start (the last
// 64 KiB).
// hung reports whether the process was ended by its own testing package
// at its -test.timeout (which a worker's is set to, a little short of
// the test's: [hung-seed-says-so]): it never answered.
func (e *EndedError) hung() bool {
	return strings.Contains(e.How, "panic: test timed out after") || strings.Contains(e.Output, "panic: test timed out after")
}

// RaceError is a data race the race detector found in a seed run in a
// worker process (a -race build): its report. When the seed also failed
// on its own (a check, a panic), Unwrap returns that failure: errors.As
// finds both, and the message shows both. The race stays the outer
// error: a race detector report poisons the whole worker process, so it
// decides the Kind.
type RaceError struct {
	Seed   uint64
	Report string
	err    error // the seed's own failure, if it had one
	// filtered: race detection's (Options.Race, -dst.race), the races the
	// filter kept in the seed's race pass. They join the seed's own
	// failure as a detector's findings do: the own failure first,
	// deciding the Kind and the Signature ([race-two-pass]).
	filtered bool
}

func (e *RaceError) Error() string {
	if e.filtered {
		if e.err != nil {
			return e.err.Error() + raceJoins + e.Report
		}
		return e.Report
	}
	msg := fmt.Sprintf("seed %d made a data race (the race detector's report, from its worker):\n%s", e.Seed, strings.TrimRight(e.Report, "\n"))
	if e.err != nil {
		msg += "\nThe seed also failed: " + e.err.Error()
	}
	return msg
}

func (e *RaceError) Unwrap() error { return e.err }

// lockdepJoins joins a seed's own failure to the lock-order findings
// that travel with it in a joined LockOrderError's text. The seed's own
// failure goes first, so the joined failure's first line -- its
// Signature -- is the seed's own failure's: exploration, shrinking and
// dstbench count signatures, and a finding must not hijack the seed's.
const lockdepJoins = "\nThe seed also made lock-order findings:\n"

// LockOrderError fails a seed whose lock-order detection (Options.Lockdep,
// -dst.lockdep) found lock-order inversions: cycles of "acquired while
// holding" orders between dst.Mutex and RWMutex instances, deadlocks a
// schedule between the run's steps could reach even though this run didn't.
// Message is lockdep's report, each cycle on its line with its edges'
// first sites.
//
// When the seed also failed on its own (a deadlock, a check, a panic),
// that failure decides the Kind and stays the seed's story: Unwrap returns
// it, the message shows both with the seed's own failure first, and the
// failure's Signature stays its own. Only an otherwise clean seed's Kind
// is "lockorder".
type LockOrderError struct {
	Message string
	err     error // the seed's own failure, if it had one
}

func (e *LockOrderError) Error() string {
	if e.err == nil {
		return e.Message
	}
	return e.err.Error() + lockdepJoins + e.Message
}

func (e *LockOrderError) Unwrap() error { return e.err }

type EndedError struct {
	Seed   uint64
	How    string
	Output string
	// ran is how long the seed had run when its worker's timeout ended
	// it, 0 if unknown.
	ran time.Duration
}

func (e *EndedError) Error() string {
	out := strings.TrimRight(e.Output, "\n")
	if out == "" {
		out = "(it printed nothing)"
	}
	if e.hung() {
		ran := "How long it had run isn't known."
		if e.ran > 0 {
			ran = fmt.Sprintf("It had been running for %v.", e.ran.Round(time.Millisecond))
		}
		// The first line is the failure's Signature: nothing in it varies
		// but the seed.
		return fmt.Sprintf("seed %d hung, or needs more time than it had: its worker gave no answer before the test's timeout (-test.timeout; a worker is ended a little before it).\n"+
			"%s If it isn't blocked, give the test more time, or replay it alone. The worker's goroutines when it was ended:\n%s", e.Seed, ran, out)
	}
	return fmt.Sprintf("seed %d ended the process (%s): os.Exit, log.Fatal or a fatal runtime error; what it printed:\n%s", e.Seed, e.How, out)
}
