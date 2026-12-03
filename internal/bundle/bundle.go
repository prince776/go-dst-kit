// Package bundle is a failure bundle's format: what dsttest writes for a
// failing seed and the dst command reads. A bundle is a directory:
//
//   - manifest.json: the run (its path, seed and fingerprint, the failure,
//     the kit, Go and platform, its faults, settings and coverage).
//   - events.jsonl: one Event per line, in step order.
//   - timeline.json: the run's timeline entries.
//   - stacks.txt: the goroutines when the run failed.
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
//
// Depends on: std only
package bundle

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Format is the format this package writes.
const Format = "dst-bundle/2.0"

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

	Package     string `json:"package"`
	Test        string `json:"test"`
	Path        string `json:"path"` // the run's Path ("seed" or "seed/forks...")
	Seed        uint64 `json:"seed"`
	Fingerprint string `json:"fingerprint"` // the trace's, %016x
	Replay      string `json:"replay"`      // the command that replays it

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

// Failure is what failed.
type Failure struct {
	Message string `json:"message"` // the error, as the report prints it
	// Kind is the failure's kind: "always", "final" (a check: Check names
	// it), "stuck", "unfinished", "deadlock", "escape", "panic", "race",
	// "ended" (the process ended), "misuse", "limit", or "fail" (Fail,
	// Failf, and any other error).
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
	// Kind is "sched", "fault", "disk", "net", "point", "check" (the
	// failure), or "user" (w.Logf, h.Logf, and the runner's other notes).
	Kind  string            `json:"kind"`
	Msg   string            `json:"msg"`
	Attrs map[string]string `json:"attrs,omitempty"`
}

// Entry is one timeline entry.
type Entry struct {
	N      int    `json:"n,omitempty"`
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
	return b, nil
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
	case strings.HasPrefix(msg, "spawn "), strings.HasPrefix(msg, "kill "), strings.HasPrefix(msg, "restart "),
		strings.HasPrefix(msg, "pause "), strings.HasPrefix(msg, "resume "), strings.HasPrefix(msg, "goroutine "),
		strings.HasPrefix(msg, "host "), strings.HasPrefix(msg, "machine "), strings.HasPrefix(msg, "fork "):
		return "sched"
	}
	return "user"
}
