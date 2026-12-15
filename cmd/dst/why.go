package main

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/prince776/go-dst-kit/internal/bundle"
	"github.com/prince776/go-dst-kit/internal/why"
)

// WhyOutput is dst why's answer (-json): the test binary's answer, and
// what the bundle shows in the window.
type WhyOutput struct {
	Test   string `json:"test"`
	Bundle string `json:"bundle"`
	// Env is the variables the run read, as a command prefix ("NAME=… "),
	// for the commands this output suggests.
	Env string `json:"env,omitempty"`
	why.Answer
	// The window's events (all kinds but watch), the goroutines that took
	// its steps, and the first fault that fired after it.
	WindowEvents []bundle.Event `json:"window_events,omitempty"`
	WindowSteps  []StepRun      `json:"window_steps,omitempty"`
	NextFault    *bundle.Event  `json:"next_fault,omitempty"`
	// Each jump's events (a rise in several steps), by the jump's From.
	JumpEvents map[uint64][]bundle.Event `json:"jump_events,omitempty"`
	// NeededAt is the step each needed fault fired in, by "event N" or
	// "call N".
	NeededAt map[string]uint64 `json:"needed_at,omitempty"`
	// Rerun is the command that continues a search that stopped at its
	// wall budget, with a bigger one.
	Rerun string `json:"rerun,omitempty"`
	// WindowSetup is set when the window starts at the run's first step:
	// the failure was decided by the setup's draws, and Config holds
	// them as the failure report prints them (faults, settings, devices,
	// features).
	// Race is set for a run under race detection (-race, -dst.race), whose
	// detector reports vary between runs.
	Race        bool     `json:"race,omitempty"`
	WindowSetup bool     `json:"window_setup,omitempty"`
	Config      []string `json:"config,omitempty"`
	// WindowFaultsUnneeded names the numbered faults that fired in the
	// window when "what it needs" shows none of them is needed.
	WindowFaultsUnneeded []string `json:"window_faults_unneeded,omitempty"`
	// RanTo is, for each step a tried swap was at, where the goroutine the
	// run picked there handed off (what it ran in that step: from its
	// resume site to this), from the bundle's step list.
	RanTo map[uint64]string `json:"ran_to,omitempty"`
}

// StepRun is consecutive steps one goroutine took.
type StepRun struct {
	From      uint64 `json:"from"`
	To        uint64 `json:"to"`
	Goroutine string `json:"goroutine"`
}

// whyCmd runs dst why: the test binary (cached as explain's) searches
// for when the failure became certain and what it needs, through its
// worker pool (-dst.why); this prints the answer with the bundle's
// events in the window ([why-explains-the-seed]).
func whyCmd(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("why", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "JSON, for an agent")
	k := fs.Int("k", 16, "futures forked at each step (more: a smoother curve, longer)")
	grid := fs.Int("grid", 16, "evenly spaced steps measured first")
	window := fs.Uint64("window", 32, "halve the rise's biggest jump down to this many steps")
	budget := fs.Int("budget", 12, "halvings at most")
	whenOnly := fs.Bool("when-only", false, "only when it became certain: not what it needs, nor what single change avoids it")
	needs := fs.Int("needs", 100, "runs \"what it needs\" may make")
	trials := fs.Int("trials", why.DefaultTrials, "single changes to try at most (0: none)")
	wall := fs.Duration("wall", 3*time.Minute, "wall-clock budget: stop starting runs after this long and print what is known (0: none)")
	same := fs.String("same", "", `"sig": the same way means the same Signature, even for a check's failure`)
	dir := fs.String("dir", ".", "build and run the test from here (in the module that has the test)")
	pos, err := parseN(fs, args, 1, 1)
	if err != nil {
		return err
	}
	if *same != "" && *same != "sig" {
		return usageError{fs, fmt.Errorf("-same is \"sig\" or empty, not %q", *same)}
	}
	for _, f := range []struct {
		name string
		v    int
	}{{"-k", *k}, {"-grid", *grid}, {"-budget", *budget}, {"-needs", *needs}, {"-window", int(min(*window, 1<<30))}} {
		if f.v < 1 { // 0 would be replaced by the default, silently
			return usageError{fs, fmt.Errorf("%s is 1 or more, not %d", f.name, f.v)}
		}
	}
	b, err := bundle.Read(pos[0])
	if err != nil {
		return err
	}
	if err := checkEnv(b.Manifest, "dst why "+filepath.Clean(pos[0])); err != nil {
		return err
	}
	if *trials < 0 {
		return usageError{fs, fmt.Errorf("-trials is 0 or more, not %d", *trials)}
	}
	if *wall < 0 {
		return usageError{fs, fmt.Errorf("-wall is 0 (no limit) or a duration such as 10m, not %v", *wall)}
	}
	q := why.Request{WallNS: int64(*wall), Path: b.Manifest.Path, K: *k, Grid: *grid, Window: *window, Budget: *budget, WhenOnly: *whenOnly, Needs: *needs, Same: *same, Trials: *trials, NoChanges: *trials == 0}
	a, err := askWhy(context.Background(), b, pos[0], *dir, q, os.Stderr)
	if err != nil {
		return err
	}
	o := annotate(b, pos[0], a)
	o.Rerun = rerunCommand(fs, o, *wall)
	if *asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(o)
	}
	writeWhy(out, o)
	return nil
}

// askWhy runs the bundle's test binary with -dst.why=q and returns its
// answer; its progress lines go to note.
func askWhy(ctx context.Context, b *bundle.Bundle, bundleDir, modDir string, q why.Request, note io.Writer) (why.Answer, error) {
	ra, err := parseReplay(b.Manifest)
	if err != nil {
		return why.Answer{}, err
	}
	// The failing path replays as the bundle's run, or nothing here is
	// about the failure the bundle holds: the same check explain makes
	// ([why-detects-drift]).
	if len(b.Steps) > 0 {
		f := b.Manifest.Failure.Step
		if f < 1 || f > uint64(len(b.Steps)) {
			f = uint64(len(b.Steps))
		}
		if _, err := capture(ctx, b, bundleDir, modDir, f, note); err != nil {
			return why.Answer{}, err
		}
	} else {
		fmt.Fprintln(note, "warning: the bundle has no step log (before dst-bundle/2.1): the replay isn't checked against it")
	}
	t0 := time.Now()
	bin, pkgDir, built, err := testBinary(ctx, bundleDir, modDir, ra)
	if err != nil {
		return why.Answer{}, err
	}
	if built {
		fmt.Fprintf(note, "dst why: built the test binary in %v (kept in %s)\n", time.Since(t0).Round(time.Millisecond), filepath.Dir(bin))
	}
	tmp, err := os.MkdirTemp("", "dst-why")
	if err != nil {
		return why.Answer{}, err
	}
	defer os.RemoveAll(tmp)
	q.Out = filepath.Join(tmp, "answer.json")
	req := filepath.Join(tmp, "request.json")
	data, _ := json.Marshal(q)
	if err := os.WriteFile(req, data, 0o644); err != nil {
		return why.Answer{}, err
	}
	args := append([]string{}, ra.test...)
	args = append(args, "-dst.why="+req, "-dst.bundle=off")
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = pkgDir
	pr, pw := io.Pipe()
	cmd.Stdout, cmd.Stderr = pw, pw
	var rest bytes.Buffer
	done := make(chan struct{})
	go func() {
		defer close(done)
		sc := bufio.NewScanner(pr)
		sc.Buffer(make([]byte, 1<<16), 1<<24)
		for sc.Scan() {
			if l := sc.Text(); strings.HasPrefix(l, "dst why: ") {
				fmt.Fprintln(note, l)
			} else {
				rest.WriteString(l + "\n")
			}
		}
		io.Copy(io.Discard, pr)
	}()
	err = cmd.Run()
	pw.Close()
	<-done
	if err != nil {
		return why.Answer{}, fmt.Errorf("the test binary failed: %v\n%s", err, lastBytes(rest.String(), 2000))
	}
	data, err = os.ReadFile(q.Out)
	if err != nil {
		return why.Answer{}, fmt.Errorf("the test never answered (it skipped, or never called dsttest.Run: dst why runs a Run's seed).\n"+
			"A test that reads the environment needs it set as for the seed's replay line.\nThe test binary printed:\n%s", lastBytes(rest.String(), 2000))
	}
	var a why.Answer
	if err := json.Unmarshal(data, &a); err != nil {
		return why.Answer{}, fmt.Errorf("the test binary's answer: %v", err)
	}
	if a.Passes {
		return why.Answer{}, replayDiffers(b.Manifest, "it passes")
	}
	if a.Error != "" {
		return why.Answer{}, fmt.Errorf("%s", a.Error)
	}
	if !sameFailure(b.Manifest, a.Kind, a.Check) {
		return why.Answer{}, replayDiffers(b.Manifest, "it fails as "+failureName(a.Kind, a.Check))
	}
	return a, nil
}

// failureWords says a failure's kind, and its check when it names one.
func failureWords(kind, check string) string {
	if check != "" {
		return fmt.Sprintf("%s (check %q)", kind, check)
	}
	return kind
}

var (
	whyEventRe = regexp.MustCompile(`^inject: fault event (\d+) at `)
	whyCallRe  = regexp.MustCompile(`^inject: call fault (\d+) at `)
)

// annotate adds what the bundle shows: the window's events and steps, the
// next fault after it, each jump's events, and where each needed fault
// fired.
func annotate(b *bundle.Bundle, dir string, a why.Answer) WhyOutput {
	o := WhyOutput{Test: b.Manifest.Test, Bundle: dir, Env: bundle.EnvPrefix(b.Manifest.Env), Answer: a}
	in := func(g why.Gap) []bundle.Event {
		var evs []bundle.Event
		for _, e := range b.Events {
			if e.Step > g.From && e.Step <= g.To && e.Kind != "watch" {
				evs = append(evs, e)
			}
		}
		return evs
	}
	if ra, err := parseReplay(b.Manifest); err == nil {
		o.Race = slices.Contains(ra.build, "-race") || slices.ContainsFunc(ra.test, func(x string) bool {
			return x == "-dst.race" || strings.HasPrefix(x, "-dst.race=") && !strings.HasSuffix(x, "=false")
		})
	}
	o.Race = o.Race || a.Kind == "race"
	if w := a.Curve.Window; w != nil {
		o.WindowEvents = in(*w)
		if w.From == 0 {
			o.WindowSetup = true
			o.Config = setupConfig(b.Manifest)
		}
		o.WindowFaultsUnneeded = unneededIn(o.WindowEvents, a.Needs)
		for s := w.From + 1; s <= w.To && int(s) <= len(b.Steps); s++ {
			g := b.Steps[s-1].Goroutine
			if n := len(o.WindowSteps); n > 0 && o.WindowSteps[n-1].Goroutine == g && o.WindowSteps[n-1].To == s-1 {
				o.WindowSteps[n-1].To = s
			} else {
				o.WindowSteps = append(o.WindowSteps, StepRun{From: s, To: s, Goroutine: g})
			}
		}
		for _, e := range b.Events {
			if e.Step > w.To && e.Kind == "fault" && (whyEventRe.MatchString(e.Msg) || whyCallRe.MatchString(e.Msg)) && !strings.HasSuffix(e.Msg, ", dropped") {
				e := e
				o.NextFault = &e
				break
			}
		}
		for _, j := range a.Curve.Jumps {
			if j.From != w.From {
				if o.JumpEvents == nil {
					o.JumpEvents = map[uint64][]bundle.Event{}
				}
				o.JumpEvents[j.From] = in(j)
			}
		}
	}
	if a.Needs != nil {
		for _, f := range a.Needs.Needed {
			re := whyEventRe
			if f.Kind == "call" {
				re = whyCallRe
			}
			for _, e := range b.Events {
				if g := re.FindStringSubmatch(e.Msg); g != nil && g[1] == fmt.Sprint(f.N) && !strings.HasSuffix(e.Msg, ", dropped") {
					if o.NeededAt == nil {
						o.NeededAt = map[string]uint64{}
					}
					o.NeededAt[fmt.Sprintf("%s %d", f.Kind, f.N)] = e.Step
					break
				}
			}
		}
	}
	if a.Changes != nil {
		for _, ch := range a.Changes.Changes {
			if ch.Kind == why.Swap && ch.Step < uint64(len(b.Steps)) {
				if o.RanTo == nil {
					o.RanTo = map[uint64]string{}
				}
				o.RanTo[ch.Step] = b.Steps[ch.Step].Handoff // the next step's record: where step s's goroutine handed off
			}
		}
	}
	return o
}

// setupConfig is the seed's configuration as the failure report prints it:
// the faults that are on with their settings, the run's settings, the
// test's devices' draws and the features.
func setupConfig(m bundle.Manifest) []string {
	var on []string
	off := 0
	for _, f := range m.Faults {
		if f.On {
			on = append(on, f.Name+" ("+f.Settings+")")
		} else {
			off++
		}
	}
	slices.Sort(on)
	faults := strings.Join(on, "; ")
	switch {
	case faults == "" && off == 0:
		faults = "none"
	case faults == "":
		faults = fmt.Sprintf("all %d off", off)
	case off > 0:
		faults += fmt.Sprintf("; %d off", off)
	}
	out := []string{"faults: " + faults, "settings: " + m.Settings}
	for _, d := range m.Devices {
		out = append(out, "device: "+d)
	}
	if len(m.Features) > 0 {
		var fs []string
		for _, k := range slices.Sorted(maps.Keys(m.Features)) {
			v := "off"
			if m.Features[k] {
				v = "on"
			}
			fs = append(fs, k+" "+v)
		}
		out = append(out, "features: "+strings.Join(fs, ", "))
	}
	return out
}

// unneededIn names the numbered faults among the window's events when
// "what it needs" is settled and none of them is needed: the failure
// happens without them, so the window isn't their doing. Empty when there
// is no such answer (-when-only, a budget that ran out, an unsettled
// search), no fault in the window, or one of them is needed.
func unneededIn(evs []bundle.Event, n *why.Needs) []string {
	if n == nil || n.Budget || n.Unreplayed || len(n.Unsettled) > 0 {
		return nil
	}
	var names []string
	for _, e := range evs {
		if e.Kind != "fault" || strings.HasSuffix(e.Msg, ", dropped") {
			continue
		}
		kind, num := "", ""
		if g := whyEventRe.FindStringSubmatch(e.Msg); g != nil {
			kind, num = "event", g[1]
		} else if g := whyCallRe.FindStringSubmatch(e.Msg); g != nil {
			kind, num = "call", g[1]
		} else {
			continue
		}
		if slices.ContainsFunc(n.Needed, func(f why.Fault) bool { return f.Kind == kind && fmt.Sprint(f.N) == num }) {
			return nil
		}
		if kind == "call" {
			names = append(names, "call fault "+num)
		} else {
			names = append(names, "fault event "+num)
		}
	}
	return names
}

// stoppedBy says whether some section stopped at the limit ("wall" or
// "needs").
func stoppedBy(o WhyOutput, limit string) bool {
	return slices.ContainsFunc(o.Sections, func(s why.Section) bool { return !s.Complete && s.Limit == limit })
}

// rerunCommand is dst why again with the limit that stopped the search
// raised (a bigger wall budget, a bigger -needs) and the flags given, when
// some part of the answer stopped at one.
func rerunCommand(fs *flag.FlagSet, o WhyOutput, wall time.Duration) string {
	partial := false
	for _, s := range o.Sections {
		partial = partial || !s.Complete
	}
	if !partial {
		return ""
	}
	raiseWall := stoppedBy(o, "wall") && wall > 0
	needs := 0
	if f := fs.Lookup("needs"); f != nil {
		needs, _ = strconv.Atoi(f.Value.String())
	}
	raiseNeeds := stoppedBy(o, "needs") && needs > 0
	cmd := o.Env + "dst why " + quoteIf(o.Bundle)
	fs.Visit(func(f *flag.Flag) {
		if (f.Name == "wall" && raiseWall) || (f.Name == "needs" && raiseNeeds) {
			return
		}
		cmd += " -" + f.Name + "=" + quoteIf(f.Value.String())
	})
	if raiseNeeds {
		cmd += fmt.Sprintf(" -needs=%d", 3*needs)
	}
	if raiseWall {
		cmd += " -wall " + (3 * wall).String()
	}
	return cmd
}

// of16 is "4 of 16".
func ofK(n, k int) string { return fmt.Sprintf("%d of %d", n, k) }

// asItWas says what the "as it was" futures are: the run with the change
// undone, forked where the change would be made.
func asItWas(ch why.Change) string {
	if ch.Kind == why.Drop {
		return "with the fault firing"
	}
	return "the original pick"
}

// writeWhy prints o for a person.
func writeWhy(w io.Writer, o WhyOutput) {
	a, c := o.Answer, o.Answer.Curve
	k := 0
	if len(c.Points) > 0 {
		k = c.Points[0].K
	}
	fmt.Fprintf(w, "%s %s failed at step %d: %s\n", o.Test, a.Path, c.F, a.Message)
	if a.Key == "check" {
		fmt.Fprintf(w, "the same way: kind %s, check %q\n", a.Kind, a.Check)
	} else {
		fmt.Fprintf(w, "the same way: kind %s, Signature %q\n", a.Kind, a.Signature)
	}
	writeSections(w, o)
	if o.Race {
		fmt.Fprintf(w, "note: this run is under race detection (-race, -dst.race): the detector's own reports vary between runs (its shadow memory evicts old accesses), so the futures below are noisy, and a share that is neither all nor none may be the detector's doing, not the program's\n")
	}
	fmt.Fprintf(w, "\nWhen it became certain: at each step, %d futures (the run up to it, then fresh randomness)\n", k)
	fmt.Fprintf(w, "%10s  %-9s %4s %5s\n", "step", "same way", "pass", "other")
	mark := func(s uint64) string {
		if c.Window != nil && (s == c.Window.From || s == c.Window.To) {
			return ">"
		}
		return " "
	}
	for _, p := range c.Points {
		fmt.Fprintf(w, "%s%9d  %-9s %4d %5d  %s\n", mark(p.Step), p.Step, ofK(p.Same, p.K), p.Pass, p.K-p.Same-p.Pass, strings.Repeat("#", p.Same*20/max(p.K, 1)))
	}
	if len(c.Points) > 0 && c.Points[0].Step == 0 {
		fmt.Fprintf(w, "from the start (step 0, only the configuration kept), %s futures fail this way\n", ofK(c.Points[0].Same, k))
	}
	switch c.Verdict {
	case why.CertainFromStart:
		if c.Scripted() {
			fmt.Fprintf(w, "\nevery future fails from step 0: the failure doesn't depend on scheduling or faults; look at the setup and the code\n")
		} else {
			fmt.Fprintf(w, "\ncertain from the start: %s futures forked at step 0 (this seed's configuration, fresh randomness) fail this way, so no single moment decides it; other seeds draw other configurations, and this says nothing about them\n", ofK(c.Points[0].Same, k))
		}
	case why.NotStable:
		u := c.Unstable
		fmt.Fprintf(w, "\nnot stable across futures: the share of futures that fail this way fell from %s at step %d to %s at step %d and rose again, so no window is named (a window at the rise would be the recovery from the fall, not the cause)\n", ofK(int(u.PFrom*float64(k)+0.5), k), u.From, ofK(int(u.PTo*float64(k)+0.5), k), u.To)
	case why.NeverCertain:
		fmt.Fprintf(w, "\nnever certain: no step had %.0f%% of its futures fail this way, so the failing step's own draws decide it (a rare, lucky seed)\n", why.High*100)
	case why.CertainAfter:
		win := c.Window
		fmt.Fprintf(w, "\ncertain after steps %d-%d: %s the same way at step %d, %s at step %d\n", win.From+1, win.To, ofK(int(win.PFrom*float64(k)+0.5), k), win.From, ofK(int(win.PTo*float64(k)+0.5), k), win.To)
		if len(c.Jumps) > 1 {
			fmt.Fprintf(w, "it rose in steps:")
			for _, j := range c.Jumps {
				fmt.Fprintf(w, " %d-%d (%.2f -> %.2f)", j.From+1, j.To, j.PFrom, j.PTo)
			}
			fmt.Fprintln(w)
		}
		if o.WindowSetup {
			writeSetupWindow(w, o, win)
		} else {
			fmt.Fprintf(w, "in steps %d-%d:\n", win.From+1, win.To)
			for i, e := range o.WindowEvents {
				if i == 40 {
					fmt.Fprintf(w, "  ... and %d more (dst trace %s -from %d -to %d)\n", len(o.WindowEvents)-40, quoteIf(o.Bundle), win.From+1, win.To)
					break
				}
				fmt.Fprintf(w, "  %s\n", line(e))
			}
			if len(o.WindowEvents) == 0 {
				fmt.Fprintf(w, "  no events: only scheduling\n")
			}
			fmt.Fprintf(w, "steps taken:")
			for i, r := range o.WindowSteps {
				if i == 12 {
					fmt.Fprintf(w, " ...")
					break
				}
				if r.From == r.To {
					fmt.Fprintf(w, " %d %s;", r.From, r.Goroutine)
				} else {
					fmt.Fprintf(w, " %d-%d %s;", r.From, r.To, r.Goroutine)
				}
			}
			fmt.Fprintln(w)
		}
		unneeded := len(o.WindowFaultsUnneeded) > 0
		if unneeded {
			fmt.Fprintf(w, "not the cause: %s fired in this window, but \"what it needs\" below shows the failure doesn't need %s (it still fails with %s dropped)\n",
				strings.Join(o.WindowFaultsUnneeded, ", "), pluralThem(len(o.WindowFaultsUnneeded)), pluralThem(len(o.WindowFaultsUnneeded)))
		}
		if o.NextFault != nil && !unneededNext(o) {
			fmt.Fprintf(w, "next fault after it: step %d: %s\n", o.NextFault.Step, o.NextFault.Text())
		}
		for _, j := range c.Jumps {
			evs, ok := o.JumpEvents[j.From]
			if !ok {
				continue
			}
			fmt.Fprintf(w, "in steps %d-%d (%.2f -> %.2f):\n", j.From+1, j.To, j.PFrom, j.PTo)
			for i, e := range evs {
				if i == 15 {
					fmt.Fprintf(w, "  ... and %d more\n", len(evs)-15)
					break
				}
				fmt.Fprintf(w, "  %s\n", line(e))
			}
		}
		if !unneeded && !o.WindowSetup {
			fmt.Fprintf(w, "look there: %sdst explain %s %d; %sdst debug %s %d\n", o.Env, quoteIf(o.Bundle), win.To, o.Env, quoteIf(o.Bundle), win.From+1)
		}
	}
	for _, d := range c.Dips {
		fmt.Fprintf(w, "less likely after steps %d-%d: %.2f -> %.2f\n", d.From+1, d.To, d.PFrom, d.PTo)
	}
	if u := c.Unstable; u != nil && c.Verdict != why.NotStable {
		what := "the verdict is weak evidence"
		switch c.Verdict {
		case why.CertainAfter:
			what = "the window is weak evidence"
		case why.CertainFromStart:
			what = "\"certain from the start\" holds for a fresh future, not for one that keeps part of this run: a later draw matters too"
		}
		fmt.Fprintf(w, "not stable across futures: the share of futures that fail this way fell from %s at step %d to %s at step %d, so %s\n", ofK(int(u.PFrom*float64(k)+0.5), k), u.From, ofK(int(u.PTo*float64(k)+0.5), k), u.To, what)
	}
	if c.WeakWindow && c.Window != nil {
		fmt.Fprintf(w, "the window's own jump is small (%.2f -> %.2f): a gradual or noisy rise, so the window is weak evidence\n", c.Window.PFrom, c.Window.PTo)
	}
	others := map[string]int{}
	total := 0
	for _, p := range c.Points {
		for _, x := range p.Others {
			others[x.Sig] += x.Count
			total += x.Count
		}
	}
	if total > 0 {
		fmt.Fprintf(w, "futures that failed another way: %d", total)
		for i, s := range topOthers(others) {
			if i == 3 {
				break
			}
			fmt.Fprintf(w, "; %dx %s", others[s], s)
		}
		fmt.Fprintln(w)
	}
	if n := a.Needs; n != nil {
		fmt.Fprintf(w, "\nWhat it needs (%d runs):\n", n.Runs)
		writeNeeds(w, o, n)
		if n.Budget {
			fmt.Fprintf(w, "  (the run budget ran out: some of these may not be needed; -needs raises it)\n")
		}
		if n.Wall {
			fmt.Fprintf(w, "  (the wall budget ran out: some of these may not be needed; -wall raises it)\n")
		}
		if len(n.Classes) > 0 {
			fmt.Fprintf(w, "  per-call faults switched off by class (weaker: it moves every later draw):\n")
			for _, cl := range n.Classes {
				fmt.Fprintf(w, "    without %s: %s\n", cl.Class, cl.Outcome)
			}
		}
	}
	if cs := a.Changes; cs != nil {
		writeChanges(w, o, cs)
	}
	fmt.Fprintf(w, "\n%d runs in %v\n", a.Runs, time.Duration(a.WallNS).Round(10*time.Millisecond))
}

func pluralThem(n int) string {
	if n == 1 {
		return "it"
	}
	return "them"
}

// unneededNext reports whether "what it needs" is settled and the first
// fault after the window isn't one of the faults it needs: pointing the
// reader at it would send them to something the failure doesn't need.
func unneededNext(o WhyOutput) bool {
	n := o.Answer.Needs
	if n == nil || n.Budget || n.Unreplayed || len(n.Unsettled) > 0 || o.NextFault == nil {
		return false
	}
	kind, num := "event", ""
	if g := whyEventRe.FindStringSubmatch(o.NextFault.Msg); g != nil {
		num = g[1]
	} else if g := whyCallRe.FindStringSubmatch(o.NextFault.Msg); g != nil {
		kind, num = "call", g[1]
	} else {
		return false
	}
	return !slices.ContainsFunc(n.Needed, func(f why.Fault) bool { return f.Kind == kind && fmt.Sprint(f.N) == num })
}

// writeSetupWindow prints a window at the run's start: what the setup
// drew, not the spawns and clock offsets that happen there.
func writeSetupWindow(w io.Writer, o WhyOutput, win *why.Gap) {
	fmt.Fprintf(w, "steps %d-%d are the run's setup: the failure is decided by the setup's draws (the configuration and settings):\n", win.From+1, win.To)
	for _, l := range o.Config {
		fmt.Fprintf(w, "  %s\n", l)
	}
	left := 0
	for _, e := range o.WindowEvents {
		if e.Kind == "user" || e.Kind == "fault" {
			fmt.Fprintf(w, "  %s\n", line(e))
		} else {
			left++
		}
	}
	if left > 0 {
		fmt.Fprintf(w, "  (%d setup events left out: spawns, clock offsets; dst trace %s -to %d lists them)\n", left, quoteIf(o.Bundle), win.To)
	}
}

// writeSections says which parts of the answer the search finished, when
// the wall budget ended it.
func writeSections(w io.Writer, o WhyOutput) {
	if o.Rerun == "" {
		return
	}
	names := map[string]string{"when": "when it became certain", "needs": "what it needs", "changes": "what single change avoids it"}
	switch {
	case stoppedBy(o, "wall") && stoppedBy(o, "needs"):
		fmt.Fprintf(w, "\nStopped at the wall budget and at the run limit of \"what it needs\" (-needs): this answer is partial.\n")
	case stoppedBy(o, "needs"):
		fmt.Fprintf(w, "\nStopped at the run limit of \"what it needs\" (-needs), not at the wall budget: this answer is partial.\n")
	default:
		fmt.Fprintf(w, "\nStopped at the wall budget: this answer is partial.\n")
	}
	for _, s := range o.Sections {
		state := "complete"
		if !s.Complete {
			state = "NOT complete"
		}
		if s.Note != "" {
			state += ": " + s.Note
		}
		fmt.Fprintf(w, "  %s: %s\n", names[s.Name], state)
	}
	fmt.Fprintf(w, "to continue with a bigger budget: %s\n", o.Rerun)
}

// faultName is how a numbered fault is called.
func faultName(f why.Fault) string {
	if f.Kind == "call" {
		return fmt.Sprintf("call fault %d", f.N)
	}
	return fmt.Sprintf("fault event %d", f.N)
}

// faultNames lists faults, "fault event 9, call fault 11".
func faultNames(fs []why.Fault) string {
	var names []string
	for _, f := range fs {
		names = append(names, faultName(f))
	}
	return strings.Join(names, ", ")
}

// writeNeeds prints the numbered faults the failure needs, and says only
// what the search's runs showed ([why-needs-own-faults]): the reduced
// run's own faults are named, and fault points, which aren't numbered,
// are counted, never called "none".
func writeNeeds(w io.Writer, o WhyOutput, n *why.Needs) {
	extra := ""
	if n.Of > 0 && n.Rounds > 1 {
		extra = " (some only took effect once others were dropped)"
	}
	switch {
	case n.Of == 0 && n.Points == 0:
		fmt.Fprintf(w, "  the run had no numbered faults: it fails without any\n")
	case n.Of == 0:
		fmt.Fprintf(w, "  the run had no numbered faults\n")
	case n.Unreplayed:
		fmt.Fprintf(w, "  dropping %d of its %d numbered faults did not replay as the same failure (%s): what it needs is not settled\n", n.Dropped, n.Of, n.Path)
	case len(n.Needed) == 0 && len(n.Unsettled) == 0 && n.OwnUnchecked:
		fmt.Fprintf(w, "  with all of its %d numbered faults dropped it still fails the same way (%s); whether a fault of its own takes effect was not checked (the wall budget ran out)\n", n.Of, n.Path)
	case len(n.Needed) == 0 && len(n.Unsettled) == 0:
		fmt.Fprintf(w, "  none of its %d numbered faults%s: with all of them dropped it still fails the same way, and no fault of its own takes effect (%s)\n", n.Of, extra, n.Path)
	case len(n.Needed) == 0:
		fmt.Fprintf(w, "  not settled: dropping its %d numbered faults lets other faults take effect (%s), and after %d rounds those were not dropped, so whether the failure needs them is not known (replay: -dst.path=%s)\n", n.Of, faultNames(n.Unsettled), n.Rounds, quoteIf(n.Path))
	default:
		fmt.Fprintf(w, "  %d of its %d numbered faults%s; with the other %d dropped it still fails the same way, and dropping one of these too doesn't:\n", len(n.Needed), n.Of, extra, n.Dropped)
		for _, f := range n.Needed {
			if f.New {
				fmt.Fprintf(w, "    %s: %s at %v (not in the seed's run: it takes effect once the others are dropped; only the replay below has it)\n", faultName(f), f.Class, time.Duration(f.At).Round(time.Millisecond))
				continue
			}
			moment := fmt.Sprintf("fault %d", f.N)
			if f.Kind == "call" {
				moment = fmt.Sprintf("fault c%d", f.N)
			}
			where := ""
			if s, ok := o.NeededAt[f.Kind+" "+fmt.Sprint(f.N)]; ok {
				where = fmt.Sprintf(", step %d", s)
			}
			fmt.Fprintf(w, "    %s: %s at %v%s (dst explain %s %s)\n", faultName(f), f.Class, time.Duration(f.At).Round(time.Millisecond), where, quoteIf(o.Bundle), quoteIf(moment))
		}
		fmt.Fprintf(w, "  replay it with only those: -dst.path=%s\n", quoteIf(n.Path))
	}
	if len(n.Needed) > 0 && len(n.Unsettled) > 0 {
		fmt.Fprintf(w, "  not settled: dropping more lets other faults take effect (%s); after %d rounds those were not dropped\n", faultNames(n.Unsettled), n.Rounds)
	}
	if n.Points > 0 {
		fmt.Fprintf(w, "  its fault points (dst.Inject, Buggify, dst.Call points: %s) fired %d times; dst why can't drop those yet, so it can't say whether the failure needs them\n", strings.Join(n.PointNames, ", "), n.Points)
	}
}

// writeChanges prints part 2: what single change avoids it.
func writeChanges(w io.Writer, o WhyOutput, cs *why.Changes) {
	fmt.Fprintf(w, "\nWhat single change avoids it")
	if cs.Range == "" {
		if cs.Verdict == why.NotSearchedScripted || cs.Verdict == why.NotSearchedUnstable {
			fmt.Fprintf(w, ": not searched: %s\n", cs.Verdict)
			return
		}
		fmt.Fprintf(w, ": nothing to try (%s)\n", cs.Verdict)
		return
	}
	fmt.Fprintf(w, " (steps %d-%d, %s: ", cs.From+1, cs.To, cs.Range)
	if cs.Wall {
		fmt.Fprintf(w, "%d single changes in them, %d tried before the wall budget ended the search; -wall raises it", cs.InRange, cs.Tried)
	} else if cs.Tried < cs.InRange {
		fmt.Fprintf(w, "%d single changes in them, tried the first %d: drops, then swaps where the curve rose most; -trials %d for all", cs.InRange, cs.Tried, cs.InRange)
	} else {
		fmt.Fprintf(w, "%d single changes, all tried", cs.InRange)
	}
	fmt.Fprintf(w, "; %d runs):\n", cs.Runs)
	if cs.Error != "" {
		fmt.Fprintf(w, "  %s\n", cs.Error)
		return
	}
	name := func(ch why.Change) string {
		if ch.Kind == why.Swap {
			return fmt.Sprintf("at step %d %s runs instead of %s", ch.Step, ch.Goroutine, ch.Instead)
		}
		f := ch.Fault
		if f.Kind == "call" {
			return fmt.Sprintf("without call fault %d (%s, step %d)", f.N, f.Class, ch.Step)
		}
		return fmt.Sprintf("without fault event %d (%s, step %d)", f.N, f.Class, ch.Step)
	}
	detail := func(ch why.Change) {
		if ch.Kind == why.Swap {
			fmt.Fprintf(w, "      %s was at %s\n", ch.Goroutine, shortFunc(ch.GoroutineAt))
			ran := ""
			if to := o.RanTo[ch.Step]; to != "" {
				ran = " and ran to " + shortFunc(to)
			}
			fmt.Fprintf(w, "      %s was at %s%s\n", ch.Instead, shortFunc(ch.InsteadAt), ran)
		}
		fmt.Fprintf(w, "      futures that fail this way: %s with the change, %s as it was (%s)\n", ofK(ch.After, ch.K), ofK(ch.Without, ch.K), asItWas(ch))
		fmt.Fprintf(w, "      replay: -dst.path=%s\n", quoteIf(ch.Path))
	}
	var avoids, path, other []why.Change
	var sameDrops []string
	same, broken := 0, 0
	for _, ch := range cs.Changes {
		switch {
		case ch.Label == why.AvoidsIt:
			avoids = append(avoids, ch)
		case ch.Outcome == why.Passes:
			path = append(path, ch)
		case ch.Outcome == why.AnotherWay:
			other = append(other, ch)
		case ch.Outcome == why.Broken:
			broken++
		case ch.Kind == why.Drop:
			sameDrops = append(sameDrops, name(ch))
		default:
			same++
		}
	}
	for _, ch := range avoids {
		if ch.Unconfirmed {
			fmt.Fprintf(w, "  looks like it avoids it, not confirmed (the wall budget ended the search before the second set of futures): %s\n", name(ch))
		} else {
			fmt.Fprintf(w, "  avoids it: %s\n", name(ch))
		}
		detail(ch)
	}
	if len(path) > 0 {
		fmt.Fprintf(w, "  passes on this path only (%d: futures fail about as often with the change as without it):\n", len(path))
		for i, ch := range path {
			if i == 3 && len(avoids) > 0 || i == 5 {
				fmt.Fprintf(w, "    ... and %d more (-json)\n", len(path)-i)
				break
			}
			fmt.Fprintf(w, "    %s (futures that fail: %s with the change, %s as it was; -dst.path=%s)\n", name(ch), ofK(ch.After, ch.K), ofK(ch.Without, ch.K), quoteIf(ch.Path))
		}
	}
	if len(other) > 0 {
		fmt.Fprintf(w, "  avoids this failure but fails another way (%d):\n", len(other))
		for i, ch := range other {
			if i == 3 {
				fmt.Fprintf(w, "    ... and %d more (-json)\n", len(other)-i)
				break
			}
			fmt.Fprintf(w, "    %s: %s\n", name(ch), ch.Signature)
		}
	}
	for _, d := range sameDrops {
		fmt.Fprintf(w, "  fails the same way %s\n", d)
	}
	if same > 0 {
		fmt.Fprintf(w, "  %d swaps fail the same way\n", same)
	}
	if broken > 0 {
		fmt.Fprintf(w, "  %d couldn't run (a kit bug: report it)\n", broken)
	}
	switch {
	case cs.InRange == 0:
		fmt.Fprintf(w, "  nothing to change in steps %d-%d: one goroutine could run at each step, and no numbered fault fired there\n", cs.From+1, cs.To)
	case cs.Verdict == why.Unsettled:
		fmt.Fprintf(w, "  not settled: the wall budget ended the search before every pass was checked against luck, or every change was tried\n")
	case cs.Verdict == why.NeedsMore:
		if cs.Tried < cs.InRange {
			fmt.Fprintf(w, "  no single change among the %d tried avoids it (%d in range; -trials %d tries them all)\n", cs.Tried, cs.InRange, cs.InRange)
		} else {
			fmt.Fprintf(w, "  needs more than one change: none of the %d single changes in steps %d-%d avoids it\n", cs.InRange, cs.From+1, cs.To)
		}
	case cs.Verdict == why.ThisPathOnly:
		fmt.Fprintf(w, "  no single change avoids it in random futures: each pass is on this path only\n")
	}
}

// topOthers is the Signatures by count, most first.
func topOthers(m map[string]int) []string {
	var out []string
	for s := range m {
		out = append(out, s)
	}
	slices.SortFunc(out, func(x, y string) int { return cmp.Or(cmp.Compare(m[y], m[x]), strings.Compare(x, y)) })
	return out
}
