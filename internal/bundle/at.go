package bundle

import (
	"fmt"
	"strings"
)

// At is the cluster at the start of one step of a run: what -dst.at
// captures and `dst explain DIR MOMENT` prints. The test binary writes
// it as one JSON line to -dst.json; the format is as experimental as the
// bundle's.
type At struct {
	// Test is the test whose Run wrote it: a replay of a subtest also runs
	// its parent's Run calls, and each writes one.
	Test string `json:"test,omitempty"`
	Step uint64 `json:"step"`
	// Reached is false if the run ended before step Step (Steps then
	// holds the steps it did take, as a drift report needs).
	Reached bool  `json:"reached"`
	Time    int64 `json:"sim_ns"`
	// Next is the goroutine that takes the step ("host/name#id").
	Next       string        `json:"next,omitempty"`
	Faults     []Entry       `json:"faults_active,omitempty"` // timeline entries still open
	Goroutines []AtGoroutine `json:"goroutines"`
	// Components are the descriptions of the devices and components that
	// have one (sim.Describer), as the failure report lists them.
	Components []string `json:"components,omitempty"`
	// Watches are the values of the run's watches (none until Harness.Watch).
	Watches map[string]string `json:"watches,omitempty"`
	// Hash and Streams are the run's own hashes at the step, which the
	// CLI compares with the bundle's.
	Hash    uint64 `json:"hash"`
	Streams uint64 `json:"streams"`
	// Steps is the run's step log up to the step (or its end), sent only
	// when the run was given hashes to check and they differed.
	Steps []Step `json:"steps,omitempty"`
	// Checked is "same" (the hashes matched), "differs", or "" (none given).
	Checked string `json:"checked,omitempty"`
	// TotalSteps is how many steps the run took, when it ended before Step.
	TotalSteps uint64 `json:"total_steps,omitempty"`
}

// AtGoroutine is one goroutine alive at the step.
type AtGoroutine struct {
	Task    string `json:"task"`    // "host/name#id"
	Host    string `json:"host"`    // "test" for the test's own
	Process string `json:"process"` // "" for the test's own
	// State is "next" (it takes the step), "runnable" (woken, waiting for
	// its turn) or "waiting".
	State string   `json:"state"`
	Waits string   `json:"waits,omitempty"` // what it waits on
	On    string   `json:"on,omitempty"`    // the object, "chan#7"
	Waker AtWake   `json:"waker"`
	Stack []string `json:"stack,omitempty"` // the program's frames, innermost first
}

// AtWake is how a goroutine last became runnable. Step 0 and no By: not
// recorded.
type AtWake struct {
	Step    uint64 `json:"step"`
	By      string `json:"by,omitempty"`
	How     string `json:"how,omitempty"` // task, spawn, timer, spinner, callback
	Via     string `json:"via,omitempty"`
	ArmedAt uint64 `json:"armed_at,omitempty"` // a Sleep's timer was armed at this step
	// Owner is the machine ("host", "host/process") whose timer or
	// callback it was: all the scheduler knows of a callback.
	Owner string `json:"owner,omitempty"`
	// Cause is what the World layer saw wake it: the other side's write,
	// close, datagram or dial, or its own disk call's end. nil when the
	// bundle has no I/O links or the wake was none of those.
	Cause *Cause `json:"cause,omitempty"`
}

// WakeFromSteps is the waker the step log alone gives task, listed woken
// in steps[i] (the record of step i+1: it was woken in step i, or by a
// timer or callback right after it). With the record's WokeHow it is the
// replay's story ([woke-how-recorded]): "task" by step i's goroutine,
// its own Sleep's timer, a spin's release, a callback (the goroutine of
// step i didn't wake it), a start; without it (an earlier bundle), How is
// "step", which says both.
func WakeFromSteps(steps []Step, i int, task string) AtWake {
	w := AtWake{Step: uint64(i), How: "step"}
	if i > 0 && i <= len(steps) {
		w.By = steps[i-1].Goroutine
	}
	if i < 0 || i >= len(steps) {
		return w
	}
	switch k := steps[i].WokeKind(task); k {
	case "":
	case "task", "spawn":
		w.How = k
	default: // timer, spinner, callback: the step's goroutine didn't wake it
		w.How, w.By = k, ""
	}
	return w
}

// Text says how the goroutine last became runnable (dst explain and the
// debugger session word it alike). A cause the World layer named
// replaces the scheduler's "a callback of X"; one it couldn't pair is
// added to it.
func (w AtWake) Text() string {
	c := w.Cause
	switch {
	case c == nil:
	case c.Sure == "unknown":
		return w.text() + "; " + c.unknownText()
	case c.Kind == "io" || w.How == "callback" || w.How == "timer" || w.How == "task" || w.How == "step":
		return "last " + c.Text()
	}
	return w.text()
}

func (w AtWake) text() string {
	via := ""
	if w.Via != "" {
		via = " on " + w.Via
	}
	switch w.How {
	case "":
		return "(its waker isn't recorded)"
	case "step":
		return fmt.Sprintf("last woken by the step %d of %s%s (or a timer or callback right after it)", w.Step, w.By, via)
	case "task":
		if call := serviceCall(w.By); call != "" {
			return fmt.Sprintf("last woken at step %d by %s%s: the reply to its call %s", w.Step, w.By, via, call)
		}
		return fmt.Sprintf("last woken at step %d by %s%s", w.Step, w.By, via)
	case "spawn":
		if w.By == "" {
			return fmt.Sprintf("started at step %d", w.Step)
		}
		return fmt.Sprintf("started at step %d by %s", w.Step, w.By)
	case "timer":
		// The Sleep may be the goroutine's own code's, or one inside a
		// device call it made (a disk's Sync sleeps for its latency): the
		// scheduler sees a Sleep either way, so the text says both.
		if w.ArmedAt == 0 { // read from the step log: the arming isn't in it
			return fmt.Sprintf("last woken by "+timerText+", after step %d", w.Step)
		}
		return fmt.Sprintf("last woken by "+timerText+", armed at step %d, after step %d", w.ArmedAt, w.Step)
	case "spinner":
		return fmt.Sprintf("last woken after step %d: it was spinning, waiting for another goroutine to make progress", w.Step)
	}
	// A callback: a timer or a device's delivery or completion (the
	// World layer can't tell which), set by the owner's incarnation. One
	// function words it for the failure view (the step list alone: no
	// owner) and the moment view (the replay names the owner).
	from := ""
	if w.Via != "" {
		from = " from its wait on " + w.Via
	}
	return fmt.Sprintf("last woken%s by %s after step %d", from, callbackText(w.Owner), w.Step)
}

// timerText is how a woken Sleep's timer is worded.
const timerText = "the timer of its own Sleep (in its code, or in a device call it made, such as a disk's Sync)"

// DevicesSuffix ends the name of a host's process that runs its devices'
// callbacks ("app/devices"): every device of the host (the disk, the
// network's end, a named device) shares it, so the scheduler can say that
// a device's callback woke a goroutine, not which device.
const DevicesSuffix = "/devices"

// callbackText words a callback that woke a goroutine, owner being the
// machine ("host", "host/process") whose incarnation set it ("" when the
// step list is all there is).
func callbackText(owner string) string {
	switch host, ok := strings.CutSuffix(owner, DevicesSuffix); {
	case owner == "":
		return "a callback (a timer or a device's delivery or completion)"
	case ok && host != "":
		return "a callback of the devices on " + host + " (a device's timer, delivery or completion)"
	}
	return "a callback of " + owner + " (a timer or a device's delivery or completion)"
}

// serviceCall is the call a service host's goroutine ("host/serve NAME#id",
// the goroutine dst.Call to a service host starts) works for, "" for any
// other task.
func serviceCall(task string) string {
	_, name := SplitTask(task)
	if call, ok := strings.CutPrefix(name, "serve "); ok && call != "" && !strings.ContainsAny(call, " ") {
		return call
	}
	return ""
}

// ShortSites is a stack's frames ("function (file:line)", as the kit's
// stacks give them) as sites a person reads: the function's package by its
// last path element, and the file by its base name
// ("ch2.(*Client).try (kv.go:130)").
func ShortSites(frames []string) []string {
	out := make([]string, 0, len(frames))
	for _, f := range frames {
		out = append(out, ShortSite(f))
	}
	return out
}

// ShortSite is one frame of ShortSites.
func ShortSite(f string) string {
	fn, loc, ok := strings.Cut(f, " (")
	if !ok {
		return f
	}
	loc = strings.TrimSuffix(loc, ")")
	if i := strings.LastIndex(fn, "/"); i >= 0 {
		fn = fn[i+1:]
	}
	if i := strings.LastIndex(loc, "/"); i >= 0 {
		loc = loc[i+1:]
	}
	return fn + " (" + loc + ")"
}
