package execution

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// pathFlags are the test binary's flags a one-path replay of EnvReads
// doesn't inherit: they choose the sweep (or its output), and a replay of
// one path refuses a sweep's.
var pathFlags = map[string]bool{
	"dst.seed": true, "dst.path": true, "dst.seeds": true, "dst.first": true,
	"dst.keepgoing": true, "dst.parallel": true, "dst.json": true, "dst.bundle": true,
	"dst.inprocess": true, "dst.budget": true, "dst.breakat": true, "dst.momentsfrom": true,
	"dst.from": true, "dst.at": true, "dst.athash": true, "dst.v": true,
	"dst.shard": true, "dst.exploreseeds": true,
}

// EnvReads runs the test binary once, as a replay of one path (args: its
// -dst.seed or -dst.path, and the detection flags), with Go's test log on
// (-test.testlogfile, the log go test keeps its cache by: the testing
// package writes "getenv NAME" for each os.Getenv and os.LookupEnv), and
// returns the names the run read, sorted and without repeats
// ([env-reads-are-names]). The names only: the log has no values, and
// nothing here reads any.
//
// The run is a process of its own and not a worker: the log is written
// when the process's tests end, and a worker doesn't end that way. It
// reads what the replay reads (the test's start, its setup and the run).
// A run that fails still ends its tests, and its log is complete; a
// process that is killed or can't start has none, and EnvReads says so.
// base is the environment the replay starts with (nil: this process's;
// dsttest gives the one this process started with, so what a test set
// itself is not already set when its replay starts); env is added to it
// (dsttest's budget for the replay). A
// replay that stopped its run early prints a line starting with
// EnvStoppedMark; stopped is that line, "" when the run went to its end.
func EnvReads(test string, args, base, env []string, limit time.Duration) (names []string, stopped string, err error) {
	dir, err := os.MkdirTemp("", "dst-testlog-")
	if err != nil {
		return nil, "", err
	}
	defer os.RemoveAll(dir)
	logfile := filepath.Join(dir, "testlog")
	var inh []string
	for _, a := range inherited() {
		name, _, _ := strings.Cut(strings.TrimPrefix(a, "-"), "=")
		if !pathFlags[name] {
			inh = append(inh, a)
		}
	}
	argv := append(inh, "-test.run="+RunPattern(test), "-test.count=1", "-test.paniconexit0=false",
		"-test.testlogfile="+logfile, "-dst.bundle=off")
	argv = append(argv, args...)
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], argv...)
	if base == nil {
		base = os.Environ()
	}
	cmd.Env = append(slices.Clone(base), env...)
	mark := &markLine{}
	cmd.Stdout, cmd.Stderr = mark, mark
	// The replay fails when the seed fails: its exit status says nothing.
	_ = cmd.Run()
	f, err := os.Open(logfile)
	if err != nil {
		return nil, "", fmt.Errorf("the replay left no test log (it ended before its tests did, or timed out after %v)", limit)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<16), 1<<20)
	header := false // the testing package flushes the log, header first, only as its tests end
	for sc.Scan() {
		if sc.Text() == "# test log" {
			header = true
		}
		if n, ok := strings.CutPrefix(sc.Text(), "getenv "); ok {
			names = append(names, n)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, "", err
	}
	if !header {
		return nil, "", fmt.Errorf("the replay's test log is empty (it was killed, or timed out after %v)", limit)
	}
	slices.Sort(names)
	return slices.Compact(names), mark.found, nil
}

// EnvStoppedMark starts the line a replay prints when its run stopped
// early for the environment capture's budget.
const EnvStoppedMark = "dst: env capture: "

// markLine is the replay's output, kept only for the EnvStoppedMark line
// (the rest is the replayed failure, which nobody reads).
type markLine struct {
	part  []byte
	found string
}

func (m *markLine) Write(p []byte) (int, error) {
	for _, c := range p {
		if c != '\n' {
			if len(m.part) < 4096 {
				m.part = append(m.part, c)
			}
			continue
		}
		if s, ok := strings.CutPrefix(string(m.part), EnvStoppedMark); ok && m.found == "" {
			m.found = s
		}
		m.part = m.part[:0]
	}
	return len(p), nil
}
