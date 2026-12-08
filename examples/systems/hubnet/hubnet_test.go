package hubnet_test

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"go/parser"
	"go/token"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/device/devicetest"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/examples/systems/hubnet"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/sim"
)

func hub(bugs hubnet.Bugs) func(env sim.Env) device.Network {
	return func(env sim.Env) device.Network { return hubnet.New(env, bugs) }
}

// udpChecks are the contract suite's datagram checks, which a network
// without datagrams has skipped.
var udpChecks = []string{"udp/boundaries", "udp/close-unblocks", "udp/connected", "udp/echo", "udp/past-deadline-wins", "udp/read-deadline", "udp/typed"}

// Verifies: [hubnet-behaves-like-net] [hubnet-lifecycle]
// Fails if: hubnet fails a check of the Net suite or of the NetLifecycle
// suite, or has any check skipped but the six datagram checks (it says it
// has no datagrams); or (negative) DeliverAcrossPartition, a hub that
// holds nothing at a partition, isn't caught by the lifecycle checks that
// cut a link.
func TestContract(t *testing.T) {
	r := &recorder{TB: t}
	devicetest.Net(r, hub(hubnet.Bugs{}))
	devicetest.NetLifecycle(r, hub(hubnet.Bugs{}))
	if len(r.errs) > 0 {
		t.Errorf("hubnet fails the contract:\n%s", strings.Join(r.errs, "\n"))
	}
	if got := r.skipped(); !slices.Equal(got, udpChecks) {
		t.Errorf("skipped checks %v, want the datagram checks %v", got, udpChecks)
	}
	r = &recorder{TB: t}
	devicetest.NetLifecycle(r, hub(hubnet.Bugs{DeliverAcrossPartition: true}))
	if got, want := r.checks(), []string{"lifecycle/nothing-crosses-boots", "lifecycle/partition-holds", "lifecycle/senders-power-loss-drops-held"}; !slices.Equal(got, want) {
		t.Errorf("DeliverAcrossPartition: failed checks %v, want %v", got, want)
	}
}

// counter is a test of a small system on a hubnet: host "srv" counts the
// increments its clients send ("inc ID\n", answered "ok\n"), remembering
// the ids it applied so that a retry isn't counted twice; three clients
// on host "cli" send increments, retrying each under the same id until it
// is acknowledged. At the end the count must be the number of increments
// acknowledged, or one more per client (its last, applied and not yet
// acknowledged). With noDedupe the server forgets ids (the planted bug):
// a connection reset between its applying an increment and the client
// reading the answer counts that increment twice. With report, the run
// notes the hub's flaps ("flaps") and its description ("described").
func counter(noDedupe, report bool) func(h *dsttest.Harness) {
	return func(h *dsttest.Harness) {
		count, acked, sent := 0, 0, 0
		seen := map[string]bool{}
		h.Host("srv", func(w *dst.World) {
			ln, err := w.Net().Listen("tcp", "srv:7")
			if err != nil {
				h.Fail(err)
				return
			}
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				w.Go(func() {
					defer c.Close()
					r := bufio.NewReader(c)
					for {
						line, err := r.ReadString('\n')
						if err != nil {
							return
						}
						if id := strings.TrimPrefix(line, "inc "); noDedupe || !seen[id] {
							seen[id] = true
							count++
						}
						if _, err := c.Write([]byte("ok\n")); err != nil {
							return
						}
					}
				})
			}
		})
		const clients = 3
		for i := range clients {
			h.Go(func(w *dst.World) {
				for n := 0; h.Phase() == dsttest.Faulty; n++ {
					sent++
					for !inc(w, fmt.Sprintf("c%d-%d", i, n)) {
						w.Sleep(5 * time.Millisecond)
					}
					acked++
					w.Sleep(10 * time.Millisecond)
				}
			})
		}
		h.Final("every increment counted once", func(*dst.World) error {
			if count < acked || count > sent {
				return fmt.Errorf("the server counted %d increments: %d were acknowledged, %d sent", count, acked, sent)
			}
			return nil
		})
		if report {
			h.Final("report the hub", func(w *dst.World) error {
				h.Note("flaps", hubOf(w).Flaps)
				h.Note("described", hubOf(w).Describe())
				return nil
			})
		}
	}
}

// inc sends one increment and reports whether it was acknowledged.
func inc(w *dst.World, id string) bool {
	ctx, cancel := dst.WithTimeout(w, context.Background(), time.Second)
	defer cancel()
	c, err := w.Net().DialContext(ctx, "tcp", "srv:7")
	if err != nil {
		return false
	}
	defer c.Close()
	// The helpers work on a connection that is no *net.TCPConn.
	if err := dst.SetNoDelay(c, true); err != nil {
		panic(err)
	}
	c.SetDeadline(w.Now().Add(time.Second))
	if _, err := c.Write([]byte("inc " + id + "\n")); err != nil {
		return false
	}
	if err := dst.CloseWrite(c); err != nil {
		panic(err)
	}
	line, err := bufio.NewReader(c).ReadString('\n')
	return err == nil && line == "ok\n"
}

// #region mount
var flaps = dsttest.Options{
	Seeds:      100,
	Faults:     fault.Enable("link.cut").With(hubnet.Faults...),
	Network:    hub(hubnet.Bugs{}), // func(env sim.Env) device.Network
	FaultPhase: 5 * time.Second, RecoveryPhase: 5 * time.Second,
}

// #endregion mount

// Verifies: [hubnet-honours-faults]
// Fails if: the counter miscounts on a hubnet whose ports flap and whose
// links are cut, in 100 seeds; or (vacuous) no port flaps in them.
func TestCounter(t *testing.T) {
	dsttest.Run(t, flaps, func(h *dsttest.Harness) {
		counter(false, false)(h)
		h.Sometimes(hubnet.MarkFlap)
	})
}

// Fails if: a sweep on a hubnet doesn't catch the planted bug (a server
// that counts a retried increment twice), which only a reset between the
// server's applying and the client's reading exposes; if the failure
// isn't a miscount; or if its report doesn't carry the hub's own line.
func TestPlantedBug(t *testing.T) {
	o := flaps
	o.Seeds, o.DeterminismChecks = 300, -1
	rep := dsttest.Sweep(t, o, counter(true, false))
	if len(rep.Failed) == 0 {
		t.Fatalf("%d seeds never caught the server that counts retries twice", rep.Runs)
	}
	f := rep.Failed[0]
	if !strings.Contains(f.Err.Error(), "the server counted") {
		t.Errorf("caught for the wrong reason: %v", f.Err)
	}
	if !slices.ContainsFunc(f.Devices, func(d string) bool { return strings.HasPrefix(d, "network: hub{") }) {
		t.Errorf("the report's devices are %q, want the hub's description", f.Devices)
	}
	t.Logf("caught at seed %d: %v", f.Seed, f.Err)
}

// Verifies: [hubnet-honours-faults]
// Fails if: with PortFlap not enabled, hubnet flaps a port or marks a
// flap in any of 30 seeds, or describes flapping ports; or (negative)
// IgnoreFaults, which flaps anyway, isn't caught.
func TestHonoursFaults(t *testing.T) {
	o := dsttest.Options{Seeds: 30, DeterminismChecks: -1, FaultPhase: 3 * time.Second, RecoveryPhase: time.Second}
	flapped := func(rep dsttest.Report) (n int, marked bool, desc []string) {
		for _, d := range dsttest.NotesOf[string](rep, "described") {
			if strings.Contains(d, "flap") {
				desc = append(desc, d)
			}
		}
		_, marked = rep.Coverage[hubnet.MarkFlap]
		return dsttest.SumNotes[int](rep, "flaps"), marked, desc
	}
	o.Network = hub(hubnet.Bugs{})
	correct := dsttest.Run(t, o, counter(false, true))
	o.Network = hub(hubnet.Bugs{IgnoreFaults: true})
	ignoring := dsttest.Sweep(t, o, counter(false, true))
	if n, marked, desc := flapped(correct); n > 0 || marked || len(desc) > 0 || len(dsttest.NotesOf[string](correct, "described")) == 0 {
		t.Errorf("no faults: %d flaps, marked %v, described as %q (of %d descriptions)", n, marked, desc, len(dsttest.NotesOf[string](correct, "described")))
	}
	if n, _, _ := flapped(ignoring); n == 0 {
		t.Errorf("IgnoreFaults: no port flapped with no fault enabled; the check can't fail")
	}
}

// #region reach
// hubOf is the run's hub, from any World of the run: every host's World,
// and the harness's own, has the run's network as its device "net" (and
// its root disk as "root"). A variable set by Options.Network's function
// wouldn't do: runs at once in one process would share it.
func hubOf(w *dst.World) *hubnet.Network { return dst.Device[*hubnet.Network](w, "net") }

// #endregion reach

// Verifies: [hubnet-reached-per-run]
// Fails if: with seeds run at once in this process (as on Windows, or
// with -dst.inprocess, and -dst.parallel above 1), a run's check reaches
// a hub its own host isn't plugged into: another run's, as a variable set
// by Options.Network's function and shared by the runs would give.
func TestHubReachedPerRun(t *testing.T) {
	if err := flag.Set("dst.inprocess", "true"); err != nil {
		t.Fatal(err)
	}
	defer flag.Set("dst.inprocess", "false")
	o := dsttest.Options{Seeds: 64, Parallel: 8, DeterminismChecks: -1, Network: hub(hubnet.Bugs{}), FaultPhase: time.Second, RecoveryPhase: time.Second}
	rep := dsttest.Sweep(t, o, func(h *dsttest.Harness) {
		name := fmt.Sprintf("srv%d", h.Seed())
		srv := h.Host(name, func(w *dst.World) {
			for h.Phase() == dsttest.Faulty {
				w.Sleep(10 * time.Millisecond)
			}
		})
		h.Final("the check reaches its own run's hub", func(*dst.World) error {
			if n := hubOf(srv.World()); n == nil || !n.Attached(name) {
				return fmt.Errorf("the hub the check reached has no host %s: it is another run's", name)
			}
			return nil
		})
	})
	if rep.Runs != 64 || len(rep.Failed) > 0 {
		t.Errorf("%d of %d runs reached another run's hub (first: %v)", len(rep.Failed), rep.Runs, firstErr(rep))
	}
}

func firstErr(rep dsttest.Report) error {
	if len(rep.Failed) == 0 {
		return nil
	}
	return rep.Failed[0].Err
}

// Verifies: [hubnet-released]
// Fails if: after a run that leaves goroutines parked on a connection and
// on an Accept, the hub still holds a host or a connection end, or the
// run didn't use the hub at all.
func TestReleased(t *testing.T) {
	var hubs []*hubnet.Network
	o := dsttest.Options{FaultPhase: time.Second, RecoveryPhase: time.Second, Network: func(env sim.Env) device.Network {
		n := hubnet.New(env, hubnet.Bugs{})
		hubs = append(hubs, n)
		return n
	}}
	used := 0
	res := dsttest.RunSeed(1, o, func(h *dsttest.Harness) {
		h.Host("srv", func(w *dst.World) {
			ln, _ := w.Net().Listen("tcp", "srv:7")
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				c.Write([]byte("hello"))
			}
		})
		h.Host("cli", func(w *dst.World) {
			c, err := w.Net().Dial("tcp", "srv:7")
			if err != nil {
				return
			}
			used = hubs[len(hubs)-1].Held()
			for {
				if _, err := c.Read(make([]byte, 1)); err != nil { // parks for good after "hello"
					return
				}
			}
		})
	}, nil)
	_ = res // the run fails or not (its goroutines are parked): Release comes either way
	if used < 4 {
		t.Fatalf("the hub held %d hosts and connection ends during the run, want 2 hosts and 2 ends at least", used)
	}
	for _, n := range hubs {
		if held := n.Held(); held != 0 {
			t.Errorf("after the run the hub holds %d hosts and connection ends, want none", held)
		}
	}
}

// Verifies: [hubnet-public-only]
// Fails if: hubnet.go imports a package of go-dst-kit other than dst,
// device, sim, fault and faults: something a network outside this
// repository couldn't import.
func TestPublicOnly(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), "hubnet.go", nil, parser.ImportsOnly)
	if err != nil {
		t.Fatal(err)
	}
	const kit = "github.com/prince776/go-dst-kit/"
	allowed := []string{"dst", "device", "sim", "fault", "fault/faults"}
	n := 0
	for _, imp := range f.Imports {
		path := strings.Trim(imp.Path.Value, `"`)
		if rest, ok := strings.CutPrefix(path, kit); ok {
			n++
			if !slices.Contains(allowed, rest) {
				t.Errorf("hubnet imports %s; a network of a test's own has only %v", path, allowed)
			}
		}
	}
	if n == 0 {
		t.Error("hubnet imports nothing of go-dst-kit: the check read the wrong file")
	}
}

// recorder is a testing.TB that keeps the suite's errors and log lines
// instead of failing the test.
type recorder struct {
	testing.TB
	errs, logs []string
}

func (r *recorder) Helper() {}
func (r *recorder) Errorf(format string, args ...any) {
	r.errs = append(r.errs, fmt.Sprintf(format, args...))
}
func (r *recorder) Logf(format string, args ...any) {
	r.logs = append(r.logs, fmt.Sprintf(format, args...))
}

func (r *recorder) checks() []string {
	var out []string
	for _, e := range r.errs {
		name, _, _ := strings.Cut(e, " ")
		if !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

func (r *recorder) skipped() []string {
	var out []string
	for _, l := range r.logs {
		if name, _, ok := strings.Cut(l, ": skipped, "); ok {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}
