package bundle

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"
)

// Cause is what woke a goroutine whose call into the World's network or
// disk returned after it had waited: the other side's operation, named by
// the World layer from the bytes (or the datagram, the close, the dial)
// themselves, never by who armed a callback.
type Cause struct {
	// Kind is "bytes", "eof", "reset", "datagram", "accept", "dial",
	// "deadline" or "io".
	Kind string `json:"kind"`
	// Step is the step the cause's call began in (the writer's Write, the
	// peer's Close, the dial), 0 when it isn't known.
	Step uint64 `json:"step,omitempty"`
	// By is the goroutine that made that call ("host/name#id").
	By string `json:"by,omitempty"`
	// What names the connection, datagram or file operation:
	// "kv:7000 -> test:40064", "Sync of /data/wal".
	What string `json:"what,omitempty"`
	// Bytes is the range [from, to) of the connection's direction the read
	// returned (kind "bytes").
	Bytes []int64 `json:"bytes,omitempty"`
	// Took is how long the call took, in simulated ns (kind "io").
	Took int64 `json:"took_ns,omitempty"`
	// More counts further calls whose bytes the read also returned.
	More int `json:"more,omitempty"`
	// Sure is "certain", "probably" or "unknown": certain only when the
	// bytes (or the datagram) were compared and the connection paired.
	Sure string `json:"sure"`
	// Why says what keeps it from certain, or the call fault the call hit.
	Why string `json:"why,omitempty"`
	// Line is the cause as one line (Sentence), for a page that can't
	// word it: set where a cause is attached to an explanation.
	Line string `json:"text,omitempty"`
}

// Sentence is the cause as one line: "woken by ..." when the call is
// named, "its call returned ..." when it isn't.
func (c Cause) Sentence() string {
	if c.Sure == "unknown" {
		return c.unknownText()
	}
	return c.Text()
}

// Link is a cause of one goroutine's wake: Task's call returned in step
// Ret; the wake it saw was made at step Wake (AtWake.Step).
type Link struct {
	Task string `json:"task"`
	Ret  uint64 `json:"ret"`
	Wake uint64 `json:"wake"`
	Cause
}

// LinkFor is the link of task's wake at step wake that its call returned
// from at or after step from (a goroutine woken but not yet run has a
// link that returns later), or nil.
func LinkFor(links []Link, task string, wake, from uint64) *Link {
	var last *Link
	for i := range links {
		l := &links[i]
		if l.Task == task && l.Wake == wake {
			if l.Ret >= from {
				return l
			}
			last = l
		}
	}
	return last
}

// CauseFor is what the I/O links say woke task at the wake made at step
// wake, whose call may return at or after step from (a goroutine woken but
// not yet run), with its sentence in Line; nil if the links name none. dst
// explain and a debugger session both use it ([debug-step-is-true]).
func CauseFor(links []Link, task string, wake, from uint64) *Cause {
	if l := LinkFor(links, task, wake, from); l != nil {
		c := l.Cause
		c.Line = c.Sentence()
		return &c
	}
	return nil
}

// LinkReturning is the link of the call task's step ret returned from, or nil.
func LinkReturning(links []Link, task string, ret uint64) *Link {
	for i := range links {
		if links[i].Task == task && links[i].Ret == ret {
			return &links[i]
		}
	}
	return nil
}

func rangeText(b []int64) string {
	if len(b) != 2 {
		return ""
	}
	if b[1]-b[0] <= 1 {
		return fmt.Sprintf("byte %d", b[0])
	}
	return fmt.Sprintf("bytes %d–%d", b[0], b[1]-1)
}

// Text says what woke the goroutine, from "woken by" on, with its
// reason when it isn't certain.
func (c Cause) Text() string {
	var s string
	by := ""
	if c.By != "" {
		by = " by " + c.By
	}
	switch c.Kind {
	case "bytes":
		s = fmt.Sprintf("%s of %s, written at step %d%s", rangeText(c.Bytes), c.What, c.Step, by)
		if c.More > 0 {
			s += fmt.Sprintf(" (and %d more writes)", c.More)
		}
	case "eof":
		s = fmt.Sprintf("the end of %s: %s closed it at step %d", c.What, c.By, c.Step)
	case "reset":
		// What is the connection's ends; a bundle written before the fix
		// may hold the unknown's phrase there ("a reset of A -> B").
		what := strings.TrimPrefix(c.What, "a reset of ")
		s = fmt.Sprintf("a reset of %s: its peer's call at step %d%s failed with it", what, c.Step, by)
		if c.By == "" {
			s = fmt.Sprintf("a reset of %s, logged by the network at step %d", what, c.Step)
		}
	case "datagram":
		s = fmt.Sprintf("a datagram %s, sent at step %d%s", c.What, c.Step, by)
	case "accept":
		s = fmt.Sprintf("a dial from %s (Dial at step %d%s)", c.What, c.Step, by)
	case "dial":
		s = fmt.Sprintf("%s (opened at step %d%s) answering", c.What, c.Step, by)
	case "deadline":
		s = fmt.Sprintf("its %s, set at step %d", c.What, c.Step)
	case "io":
		s = fmt.Sprintf("the end of its own %s (began at step %d, took %v)", c.What, c.Step, time.Duration(c.Took))
	default:
		s = c.Kind
	}
	if c.Sure == "probably" && c.Why != "" {
		s += " (probably: " + c.Why + ")"
	} else if c.Why != "" && c.Sure == "certain" {
		s += " (" + c.Why + ")"
	}
	return "woken by " + s
}

// unknownText is what a cause the World layer couldn't pair says: what the
// call returned, and why it can't name the other side's call.
func (c Cause) unknownText() string {
	what := c.What
	if what == "" {
		what = c.Kind
	}
	return fmt.Sprintf("its call returned %s (the other side's call isn't known: %s)", what, c.Why)
}

// writeLinks writes links to file, gzipped, a tab-separated line each:
// task, the step its call returned in, the step of the wake it saw, the
// cause's kind, step, goroutine and subject, the byte range, the call's
// duration, the further calls, the certainty and its reason.
func writeLinks(file string, links []Link) error {
	var buf bytes.Buffer
	z := gzip.NewWriter(&buf)
	w := bufio.NewWriter(z)
	clean := strings.NewReplacer("\t", " ", "\n", " ")
	for _, l := range links {
		rng := ""
		if len(l.Bytes) == 2 {
			rng = fmt.Sprintf("%d,%d", l.Bytes[0], l.Bytes[1])
		}
		fmt.Fprintf(w, "%s\t%d\t%d\t%s\t%d\t%s\t%s\t%s\t%d\t%d\t%s\t%s\n", clean.Replace(l.Task), l.Ret, l.Wake, l.Kind, l.Step,
			clean.Replace(l.By), clean.Replace(l.What), rng, l.Took, l.More, l.Sure, clean.Replace(l.Why))
	}
	if err := w.Flush(); err != nil {
		return err
	}
	if err := z.Close(); err != nil {
		return err
	}
	return os.WriteFile(file, buf.Bytes(), 0o644)
}

func readLinks(data []byte) ([]Link, error) {
	z, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	raw, err := io.ReadAll(io.LimitReader(z, 1<<34))
	if err != nil {
		return nil, err
	}
	links := []Link{}
	for n, line := range strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n") {
		if line == "" {
			continue
		}
		f := strings.Split(line, "\t")
		if len(f) < 12 {
			return nil, fmt.Errorf("line %d: %d fields, want 12", n+1, len(f))
		}
		var nums [5]uint64
		var errs []error
		for i, k := range []int{1, 2, 4, 9} {
			v, err := strconv.ParseUint(f[k], 10, 64)
			errs = append(errs, err)
			nums[i] = v
		}
		took, e5 := strconv.ParseInt(f[8], 10, 64)
		errs = append(errs, e5)
		if err := errors.Join(errs...); err != nil {
			return nil, fmt.Errorf("line %d: %v", n+1, err)
		}
		l := Link{Task: f[0], Ret: nums[0], Wake: nums[1]}
		l.Kind, l.Step, l.By, l.What, l.Took, l.More, l.Sure, l.Why = f[3], nums[2], f[5], f[6], took, int(nums[3]), f[10], f[11]
		if f[7] != "" {
			a, b, _ := strings.Cut(f[7], ",")
			x, e1 := strconv.ParseInt(a, 10, 64)
			y, e2 := strconv.ParseInt(b, 10, 64)
			if err := errors.Join(e1, e2); err != nil {
				return nil, fmt.Errorf("line %d: %v", n+1, err)
			}
			l.Bytes = []int64{x, y}
		}
		links = append(links, l)
	}
	return links, nil
}
