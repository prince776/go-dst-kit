package hubnet_test

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/examples/systems/hubnet"
)

// A failing run writes a bundle, and a bundle written by this kit holds
// links.tsv.gz: what woke each goroutine whose network call returned after
// it waited. This test reads it as a file (the columns are the bundle's
// documented ones) and checks the links against what the program itself
// wrote, on a network of a test's own: the kit names the Write that woke a
// read on any network that pairs its connections' addresses, not only on
// the built-in one.

const recW = len("c01a:00012;")

// linkProgram: host srv accepts connections and reads them to the end;
// hosts cli and cli2 dial it and write self-describing records ("c01:00012;":
// the connection's tag and a sequence number) in Writes of one to three
// records. Each reader keeps its connection's whole stream, and notes the
// offset of every read; the run ends in a failure so that a bundle is
// written.
func linkProgram(reads *sync_reads) func(h *dsttest.Harness) {
	return func(h *dsttest.Harness) {
		h.Host("srv", func(w *dst.World) {
			ln, err := w.Net().Listen("tcp", "srv:7")
			if err != nil {
				return
			}
			for n := 1; ; n++ {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				w.GoNamed(fmt.Sprintf("rd-%d", n), func() {
					var stream []byte
					var offs []int
					buf := make([]byte, 7)
					for {
						k, err := c.Read(buf)
						if k > 0 {
							offs = append(offs, len(stream))
							stream = append(stream, buf[:k]...)
						}
						if err != nil {
							break
						}
					}
					reads.add(fmt.Sprintf("rd-%d", n), stream, offs)
				})
			}
		})
		for i, host := range []string{"cli", "cli2"} {
			h.Host(host, func(w *dst.World) {
				for n := 0; n < 6; n++ {
					c, err := w.Net().Dial("tcp", "srv:7")
					if err != nil {
						return
					}
					// Two writers share the connection, each with its own tag;
					// one Write at a time (a lock), as a program that shares a
					// connection does.
					done := dst.MakeChan[struct{}](w, 2)
					var mu dst.Mutex
					for _, x := range []string{"a", "b"} {
						tag := fmt.Sprintf("c%d%d%s", i, n, x)
						w.GoNamed("wr-"+tag, func() {
							seq := 0
							for j := 0; j < 8; j++ {
								var b []byte
								for range 1 + w.Rand().IntN(3) {
									seq++
									b = append(b, fmt.Sprintf("%s:%05d;", tag, seq)...)
								}
								mu.Lock()
								c.Write(b)
								mu.Unlock()
								w.Sleep(time.Duration(1+w.Rand().IntN(5)) * time.Millisecond)
							}
							done.Send(struct{}{})
						})
					}
					done.Recv()
					done.Recv()
					c.Close()
					w.Sleep(80 * time.Millisecond)
				}
				w.Sleep(time.Hour)
			})
		}
		h.Final("force a bundle", func(*dst.World) error { return fmt.Errorf("fail on purpose, to write the bundle") })
	}
}

// sync_reads collects what the readers saw, by goroutine name.
type sync_reads struct {
	streams map[string][]byte
	offs    map[string][]int
}

func (s *sync_reads) add(name string, stream []byte, offs []int) {
	s.streams[name], s.offs[name] = stream, offs
}

// link is a row of links.tsv.gz.
type link struct {
	task, kind, by, what, sure string
	ret, wake, step            uint64
	from, to                   int
}

func readLinks(t *testing.T, dir string) []link {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "links.tsv.gz"))
	if err != nil {
		t.Fatalf("the bundle has no links file: %v", err)
	}
	z, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	var out []link
	sc := bufio.NewScanner(z)
	sc.Buffer(make([]byte, 1<<20), 1<<26)
	for sc.Scan() {
		f := strings.Split(sc.Text(), "\t")
		if len(f) != 12 {
			t.Fatalf("a links row has %d columns, want 12: %q", len(f), sc.Text())
		}
		l := link{task: f[0], kind: f[3], by: f[5], what: f[6], sure: f[10]}
		l.ret, _ = strconv.ParseUint(f[1], 10, 64)
		l.wake, _ = strconv.ParseUint(f[2], 10, 64)
		l.step, _ = strconv.ParseUint(f[4], 10, 64)
		if a, b, ok := strings.Cut(f[7], ","); ok {
			l.from, _ = strconv.Atoi(a)
			l.to, _ = strconv.Atoi(b)
		}
		out = append(out, l)
	}
	return out
}

// stepTasks is steps.tsv.gz's goroutine column, by step.
func stepTasks(t *testing.T, dir string) []string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "steps.tsv.gz"))
	if err != nil {
		t.Fatal(err)
	}
	z, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(z)
	var out []string
	for _, l := range strings.Split(strings.TrimSuffix(string(b), "\n"), "\n") {
		out = append(out, strings.Split(l, "\t")[1])
	}
	return out
}

// Verifies: [links-name-the-write]
// Fails if: on hubnet, a network of a test's own, a certain link of a read
// that waited names a Write other than the one whose record holds the
// read's first byte (the records the writers wrote outside the kit, found
// again in the stream the reader kept: the link's goroutine must be that
// connection's writer), or its step isn't one the step list gives that
// goroutine; or (vacuous) fewer than 30 certain links, an accept or a dial
// link missing, or a link that isn't certain.
func TestLinksNameTheWrite(t *testing.T) {
	dir := t.TempDir()
	prev := flag.Lookup("dst.bundle").Value.String()
	if err := flag.Set("dst.bundle", dir); err != nil {
		t.Fatal(err)
	}
	defer flag.Set("dst.bundle", prev)
	// In this process, so that the readers' record is the test's own.
	prevIn := flag.Lookup("dst.inprocess").Value.String()
	if err := flag.Set("dst.inprocess", "true"); err != nil {
		t.Fatal(err)
	}
	defer flag.Set("dst.inprocess", prevIn)
	reads := &sync_reads{streams: map[string][]byte{}, offs: map[string][]int{}}
	r := &recorder{TB: t}
	o := dsttest.Options{Seeds: 1, Network: hub(hubnet.Bugs{}), DeterminismChecks: -1, FaultPhase: time.Second, RecoveryPhase: 400 * time.Millisecond}
	// The reads' record is the rerun's (the bundle's), kept in this process:
	// the sweep's own run is in a worker, which this test's variable can't reach.
	dsttest.Run(r, o, linkProgram(reads))
	if len(r.errs) == 0 {
		t.Fatal("the run was meant to fail, to write a bundle")
	}
	m := regexp.MustCompile(`bundle: (\S+) `).FindStringSubmatch(r.errs[0])
	if m == nil {
		t.Fatalf("no bundle in the failure:\n%s", r.errs[0])
	}
	links := readLinks(t, m[1])
	steps := stepTasks(t, m[1])
	if len(reads.streams) == 0 {
		t.Fatal("the readers noted nothing: the run's goroutines didn't run in this process")
	}
	certain, accepts, dials := 0, 0, 0
	for _, l := range links {
		switch l.kind {
		case "accept":
			accepts++
		case "dial":
			dials++
		case "bytes":
			_, name, _ := strings.Cut(l.task, "/")
			name, _, _ = strings.Cut(name, "#")
			stream, offs := reads.streams[name], reads.offs[name]
			ok := false
			for _, off := range offs {
				if off == l.from {
					ok = true
				}
			}
			if !ok || l.from/recW*recW+recW > len(stream) {
				continue
			}
			if l.sure != "certain" {
				t.Errorf("a link on hubnet isn't certain: %+v", l)
				continue
			}
			certain++
			tag, _, _ := strings.Cut(string(stream[l.from/recW*recW:]), ":")
			_, by, _ := strings.Cut(l.by, "/")
			by, _, _ = strings.Cut(by, "#")
			if by != "wr-"+tag || l.step < 1 || int(l.step) > len(steps) || steps[l.step-1] != l.by {
				t.Errorf("%s's read of bytes %d-%d is linked to %s at step %d (the step list has %q there); the record there is %s's", l.task, l.from, l.to, l.by, l.step, steps[min(int(l.step), len(steps))-1], tag)
			}
		}
	}
	if certain < 30 || accepts == 0 || dials == 0 {
		t.Errorf("%d certain links, %d accepts, %d dials: vacuous", certain, accepts, dials)
	}
}
