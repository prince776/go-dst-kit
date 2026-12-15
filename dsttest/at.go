package dsttest

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/prince776/go-dst-kit/internal/bundle"
	"github.com/prince776/go-dst-kit/internal/sched"
)

// -dst.at=N, with -dst.seed or -dst.path, stops the run at the start of
// step N and writes what the cluster looked like there, as one line of
// JSON (bundle.At), to -dst.json. The step is the scheduler's: the 1-based
// number the bundle's events and step log use. dst explain DIR MOMENT
// runs it on a cached test binary.
//
// The laws are in the package documentation.
var (
	flagAt     = flag.Uint64("dst.at", 0, "with -dst.seed or -dst.path and -dst.json: stop at the start of this step and write the cluster's state there (one JSON line) to -dst.json; the run isn't failed")
	flagAtHash = flag.String("dst.athash", "", "with -dst.at: the bundle's decision and stream hashes at that step, HASH:STREAMS in hex; a capture of a run that differs carries its step log")
)

// atCheck is the hashes -dst.athash gives.
type atCheck struct{ hash, streams uint64 }

func parseAtHash(s string) (*atCheck, error) {
	if s == "" {
		return nil, nil
	}
	a, b, ok := strings.Cut(s, ":")
	h, e1 := strconv.ParseUint(a, 16, 64)
	st, e2 := strconv.ParseUint(b, 16, 64)
	if !ok || e1 != nil || e2 != nil {
		return nil, fmt.Errorf("dsttest: -dst.athash=%q: want HASH:STREAMS in hex", s)
	}
	return &atCheck{h, st}, nil
}

// atTask matches a task's goroutine in a Go stack dump.
var taskMainRe = regexp.MustCompile(`internal/sched\.\(\*Task\)\.main\((0x[0-9a-f]+)`)

// stacksOf is the stack frames of the run's tasks' goroutines, cut to the
// program's, by task.
func stacksOf(tasks []*sched.Task) map[*sched.Task][]string {
	var buf []byte
	for n := 4 << 20; ; n *= 2 {
		buf = make([]byte, n)
		if got := runtime.Stack(buf, true); got < n {
			buf = buf[:got]
			break
		}
		if n >= 1<<30 {
			break
		}
	}
	byAddr := map[string]*sched.Task{}
	for _, t := range tasks {
		byAddr[fmt.Sprintf("%p", t)] = t
	}
	out := map[*sched.Task][]string{}
	for _, g := range strings.Split(string(buf), "\n\ngoroutine ") {
		m := taskMainRe.FindStringSubmatch(g)
		if m == nil {
			continue
		}
		if t := byAddr[m[1]]; t != nil {
			_, body, _ := strings.Cut(g, "\n")
			out[t] = sched.ProgramFrames(body)
		}
	}
	return out
}

// capture is the cluster's state between steps (the scheduler's, as an
// Always runs): next is the task that takes the step about to begin, nil
// if the caller doesn't know. Wakers are there only in a run that records
// its steps.
func (h *Harness) capture(next *sched.Task) *bundle.At {
	s := h.sim.S
	at := &bundle.At{Step: s.Steps(), Reached: true, Time: int64(s.Now()), Goroutines: []bundle.AtGoroutine{}}
	if next != nil {
		at.Step = s.Steps()
		at.Next = next.String()
	}
	base := h.start()
	for _, e := range h.Timeline() {
		if e.To.IsZero() {
			at.Faults = append(at.Faults, bundle.Entry{N: e.N, Call: e.call, Fault: e.Fault, What: e.What, Target: e.Target, From: int64(e.From.Sub(base)), To: -1})
		}
	}
	var live []*sched.Task
	for _, t := range s.Tasks() {
		if !t.Done() && !t.Killed() {
			live = append(live, t)
		}
	}
	stacks := stacksOf(live)
	for _, t := range live {
		host, proc := h.whereIs(t.Machine)
		g := bundle.AtGoroutine{Task: t.String(), Host: host, Process: proc, Waits: t.Blocked(), On: t.WaitingOn(), Stack: stacks[t]}
		w := t.Woken()
		g.Waker = bundle.AtWake{Step: w.Step, By: w.By, How: w.How, Via: w.Via, ArmedAt: w.ArmedAt, Owner: w.Owner}
		switch {
		case t == next:
			g.State = "next"
		case t.Runnable():
			g.State = "runnable"
		default:
			g.State = "waiting"
		}
		at.Goroutines = append(at.Goroutines, g)
	}
	slices.SortFunc(at.Goroutines, func(a, b bundle.AtGoroutine) int {
		return strings.Compare(a.Task, b.Task)
	})
	at.Components = h.describe()
	at.Watches = h.watchValues()
	return at
}

// atCapture is the scheduler's OnAt: it captures the cluster at the start
// of step opts.atStep, and checks the run's hashes against the bundle's.
func (h *Harness) atCapture(t *sched.Task) {
	at := h.capture(t)
	log := h.sim.S.StepLog()
	if n := len(log); n > 0 {
		at.Hash, at.Streams = log[n-1].Hash, log[n-1].Streams
		if c := h.opts.atCheck; c != nil {
			at.Checked = "same"
			if c.hash != at.Hash || c.streams != at.Streams {
				at.Checked = "differs"
				at.Steps = bundleSteps(log, nil)
			}
		}
	}
	*h.opts.atOut = *at
}

// atEnded fills the capture of a run that ended before its step.
func atEnded(o Options, steps uint64, log []sched.StepRecord) {
	if o.atOut == nil || o.atOut.Reached {
		return
	}
	o.atOut.Step, o.atOut.TotalSteps = o.atStep, steps
	o.atOut.Goroutines = []bundle.AtGoroutine{}
	if o.atCheck != nil {
		o.atOut.Checked = "differs"
		o.atOut.Steps = bundleSteps(log, nil)
	}
}

func isAtStopped(err error) bool { return errors.Is(err, sched.ErrAtStopped) }

// writeAt appends the capture, as one JSON line, to path ("-": stdout).
func writeAt(path string, at *bundle.At) error {
	var w io.Writer = os.Stdout
	if path != "-" {
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
		if err != nil {
			return err
		}
		defer f.Close()
		w = f
	}
	b, err := json.Marshal(at)
	if err != nil {
		return err
	}
	_, err = w.Write(append(b, '\n'))
	return err
}
