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
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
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
	whenOnly := fs.Bool("when-only", false, "only when it became certain, not what it needs")
	needs := fs.Int("needs", 100, "runs \"what it needs\" may make")
	same := fs.String("same", "", `"sig": the same way means the same Signature, even for a check's failure`)
	dir := fs.String("dir", ".", "build and run the test from here (in the module that has the test)")
	pos, err := parseN(fs, args, 1, 1)
	if err != nil {
		return err
	}
	if *same != "" && *same != "sig" {
		return usageError{fs, fmt.Errorf("-same is \"sig\" or empty, not %q", *same)}
	}
	b, err := bundle.Read(pos[0])
	if err != nil {
		return err
	}
	if err := checkEnv(b.Manifest, "dst why "+filepath.Clean(pos[0])); err != nil {
		return err
	}
	q := why.Request{Path: b.Manifest.Path, K: *k, Grid: *grid, Window: *window, Budget: *budget, WhenOnly: *whenOnly, Needs: *needs, Same: *same}
	a, err := askWhy(context.Background(), b, pos[0], *dir, q, os.Stderr)
	if err != nil {
		return err
	}
	o := annotate(b, pos[0], a)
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
	if a.Error != "" {
		return why.Answer{}, fmt.Errorf("%s", a.Error)
	}
	return a, nil
}

var (
	whyEventRe = regexp.MustCompile(`^inject: fault event (\d+) at `)
	whyCallRe  = regexp.MustCompile(`^inject: call fault (\d+) at `)
)

// annotate adds what the bundle shows: the window's events and steps, the
// next fault after it, each jump's events, and where each needed fault
// fired.
func annotate(b *bundle.Bundle, dir string, a why.Answer) WhyOutput {
	o := WhyOutput{Test: b.Manifest.Test, Bundle: dir, Answer: a}
	in := func(g why.Gap) []bundle.Event {
		var evs []bundle.Event
		for _, e := range b.Events {
			if e.Step > g.From && e.Step <= g.To && e.Kind != "watch" {
				evs = append(evs, e)
			}
		}
		return evs
	}
	if w := a.Curve.Window; w != nil {
		o.WindowEvents = in(*w)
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
	return o
}

// of16 is "4 of 16".
func ofK(n, k int) string { return fmt.Sprintf("%d of %d", n, k) }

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
		fmt.Fprintf(w, "\ncertain from the start: almost every run under this setup fails this way, so no single moment decides it\n")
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
		if o.NextFault != nil {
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
		fmt.Fprintf(w, "look there: dst explain %s %d; dst debug %s %d\n", quoteIf(o.Bundle), win.To, quoteIf(o.Bundle), win.From+1)
	}
	for _, d := range c.Dips {
		fmt.Fprintf(w, "less likely after steps %d-%d: %.2f -> %.2f\n", d.From+1, d.To, d.PFrom, d.PTo)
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
		switch {
		case n.Of == 0:
			fmt.Fprintf(w, "  the run had no numbered faults: it fails without any\n")
		case len(n.Needed) == 0:
			fmt.Fprintf(w, "  none of its %d numbered faults: with all of them dropped it still fails the same way (%s)\n", n.Of, n.Path)
		default:
			fmt.Fprintf(w, "  %d of its %d numbered faults; with the other %d dropped it still fails the same way, and dropping one of these too doesn't:\n", len(n.Needed), n.Of, n.Dropped)
			for _, f := range n.Needed {
				name, moment := fmt.Sprintf("fault event %d", f.N), fmt.Sprintf("fault %d", f.N)
				if f.Kind == "call" {
					name, moment = fmt.Sprintf("call fault %d", f.N), fmt.Sprintf("fault c%d", f.N)
				}
				where := ""
				if s, ok := o.NeededAt[f.Kind+" "+fmt.Sprint(f.N)]; ok {
					where = fmt.Sprintf(", step %d", s)
				}
				fmt.Fprintf(w, "    %s: %s at %v%s (dst explain %s %s)\n", name, f.Class, time.Duration(f.At).Round(time.Millisecond), where, quoteIf(o.Bundle), quoteIf(moment))
			}
			fmt.Fprintf(w, "  replay it with only those: -dst.path=%s\n", quoteIf(n.Path))
		}
		if n.Budget {
			fmt.Fprintf(w, "  (the run budget ran out: some of these may not be needed; -needs raises it)\n")
		}
		if len(n.Classes) > 0 {
			fmt.Fprintf(w, "  per-call faults switched off by class (weaker: it moves every later draw):\n")
			for _, cl := range n.Classes {
				fmt.Fprintf(w, "    without %s: %s\n", cl.Class, cl.Outcome)
			}
		}
	}
	fmt.Fprintf(w, "\n%d runs in %v\n", a.Runs, time.Duration(a.WallNS).Round(10*time.Millisecond))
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
