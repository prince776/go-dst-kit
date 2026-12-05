// Package determinism holds one test: a program that uses every facility
// of the World at once, and the history of each of its seeds, recorded
// (testdata/golden.txt). See TestOneHistoryPerSeed.
package determinism

import (
	"bufio"
	"context"
	"fmt"
	mrand "math/rand/v2"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/fault/faults"
)

// options are the torture program's: every built-in fault enabled (the
// swarm turns each off in some seeds), a second of faults.
func options() dsttest.Options {
	var names []string
	for _, f := range faults.All() {
		names = append(names, f.Name())
	}
	return dsttest.Options{Faults: fault.Enable(names...).Enable(fault.Points), FaultPhase: time.Second, RecoveryPhase: 300 * time.Millisecond, DeterminismChecks: -1}
}

// digest is what the program saw, in the order it saw it: every value
// read from a channel, a socket, a file, a clock, a random stream. The
// trace's fingerprint hashes the schedule; this hashes the values.
type digest struct{ sum uint64 }

func (d *digest) mix(what string, v uint64) {
	for i := 0; i < len(what); i++ {
		d.sum = (d.sum ^ uint64(what[i])) * 1099511628211
	}
	for i := 0; i < 8; i++ {
		d.sum = (d.sum ^ (v >> (8 * i) & 0xff)) * 1099511628211
	}
}

var hosts = []string{"a", "b", "c"}

// torture is the program. It is no system: it is every source of
// ordering the World has, each feeding the next. bug, if not "", plants
// one way to lose determinism (the test's negative cases):
//
//	"wallclock":   a decision read from the real clock
//	"maporder":    a map's iteration order choosing who is sent to first
//	"wrongstream": a draw from the process's global generator
func torture(bug string) func(h *dsttest.Harness) {
	return func(h *dsttest.Harness) {
		d := &digest{sum: 14695981039346656037}
		h.OnLoss(func(*dsttest.Host) bool { return false }, func(*dsttest.Host) {})
		for _, name := range hosts {
			h.Host(name, node(h, d, name, bug))
		}
		stepFailed, clientAnswered := h.Sometimes("a step failed"), h.Sometimes("a client got an answer")
		// A second process on a: a kill takes it alone.
		h.Process(h.Hosts()[0], "sidecar", func(w *dst.World) {
			for n := uint64(0); ; n++ {
				if err := dst.Step(w, "sidecar.step"); err != nil {
					d.mix("sidecar step failed", n)
					stepFailed()
				}
				if dst.WriteFile(w.FS(), "side", fmt.Appendf(nil, "%d", n), 0o644) == nil {
					d.mix("sidecar wrote", n)
				}
				w.Sleep(time.Duration(5+w.Rand().IntN(20)) * time.Millisecond)
			}
		})
		// The workload: two clients, calling whoever answers, while the
		// faults last; then one who restarts a host by hand.
		for c := range 2 {
			h.Go(func(w *dst.World) {
				for n := 0; h.Phase() == dsttest.Faulty; n++ {
					to := hosts[w.Rand().IntN(len(hosts))]
					reply := call(w, to, fmt.Sprintf("client %d call %d", c, n))
					d.mix("client "+to+" "+reply, uint64(n))
					if reply != "" {
						clientAnswered()
					}
					w.Sleep(time.Duration(1+w.Rand().IntN(30)) * time.Millisecond)
				}
			})
		}
		h.Go(func(w *dst.World) {
			w.Sleep(time.Duration(100+w.Rand().IntN(400)) * time.Millisecond)
			m := h.Hosts()[1+w.Rand().IntN(2)]
			m.Kill()
			w.Sleep(time.Duration(w.Rand().IntN(50)) * time.Millisecond)
			m.PowerOn()
			d.mix("restarted "+m.Name(), uint64(h.Elapsed()))
		})
		h.Final("digest", func(w *dst.World) error {
			d.mix("the end", uint64(h.Elapsed()))
			h.Note("digest", d.sum)
			return nil
		})
	}
}

// call sends line to a host over TCP and returns its reply ("" for any
// failure), under a context's deadline.
func call(w *dst.World, to, line string) string {
	ctx, cancel := dst.WithTimeout(w, context.Background(), 80*time.Millisecond)
	defer cancel()
	conn, err := w.Net().DialContext(ctx, "tcp", to+":7000")
	if err != nil {
		return ""
	}
	defer conn.Close()
	conn.SetDeadline(w.Now().Add(80 * time.Millisecond))
	if _, err := fmt.Fprintln(conn, line); err != nil {
		return ""
	}
	reply, _ := bufio.NewReader(conn).ReadString('\n')
	return strings.TrimSpace(reply)
}

// node is one host's program.
func node(h *dsttest.Harness, d *digest, name string, bug string) func(w *dst.World) {
	var (
		bootedWithLog      = h.Sometimes("a host booted with a log")
		bootedWithSnapshot = h.Sometimes("a host booted with a snapshot")
		unsyncedSurvived   = h.Sometimes("an unsynced name survived a crash")
		lineRefused        = h.Sometimes("a line was refused: the channel was full")
		selectTimedOut     = h.Sometimes("a select timed out")
		fsyncFailed        = h.Sometimes("an fsync failed")
		snapshotRenamed    = h.Sometimes("a snapshot was renamed into place")
		datagramArrived    = h.Sometimes("a datagram arrived")
		afterFuncRan       = h.Sometimes("an AfterFunc ran")
		pointFailed        = h.Sometimes("a fault point failed")
		hostAnswered       = h.Sometimes("a host got an answer")
	)
	return func(w *dst.World) {
		fsys := w.FS()
		// What the last incarnation left: the log (maybe torn), the
		// snapshot (renamed into place or not).
		logged, _ := dst.ReadFile(fsys, "log")
		snap, _ := dst.ReadFile(fsys, "snap")
		d.mix(name+" boots with log", uint64(len(logged)))
		if len(logged) > 0 {
			bootedWithLog()
		}
		if len(snap) > 0 {
			bootedWithSnapshot()
		}
		d.mix(name+" boots with snap "+string(snap), uint64(w.Now().UnixNano()))
		// Names never synced: which survived is the disk's to decide.
		if entries, err := fsys.ReadDir("."); err == nil {
			for _, e := range entries {
				d.mix(name+" boots with the name "+e.Name(), 0)
				if strings.HasPrefix(e.Name(), "scratch") {
					unsyncedSurvived()
				}
			}
		}
		log, err := fsys.OpenFile("log", os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o644)
		if err != nil {
			d.mix(name+" can't open its log", 0)
			return
		}
		dst.SyncDir(fsys, ".")

		var (
			mu      dst.Mutex // guards queue
			queue   []string
			arrived = dst.NewCond(&mu)
			rw      dst.RWMutex // guards heard
			heard   = map[string]uint64{}
			once    dst.Once
			ops     dst.Int64
			flag    dst.Bool
			lines   = dst.MakeChan[string](w, 4) // buffered: the handlers' lines
			tick    = dst.MakeChan[int](w, 0)    // unbuffered: the ticker's turns
		)
		ctx, stop := dst.WithCancel(w, context.Background())
		defer stop()

		// TCP: a handler per connection; a line goes to the buffered
		// channel, or is refused when it is full (a select's default).
		if ln, err := w.Net().Listen("tcp", name+":7000"); err == nil {
			w.Go(func() {
				for {
					conn, err := ln.Accept()
					if err != nil {
						return
					}
					w.Go(func() {
						defer conn.Close()
						conn.SetDeadline(w.Now().Add(60 * time.Millisecond))
						line, err := bufio.NewReader(conn).ReadString('\n')
						if err != nil {
							return
						}
						took := false
						dst.Select(w,
							dst.OnSend(lines, strings.TrimSpace(line), func() { took = true }),
							dst.Default(func() { lineRefused() }),
						)
						fmt.Fprintf(conn, "%s took=%v ops=%d\n", name, took, ops.Add(1))
					})
				}
			})
		}
		// The channel's reader queues lines under the Mutex and signals.
		w.Go(func() {
			for {
				dst.Select(w,
					dst.OnRecv(lines, func(line string, _ bool) {
						mu.Lock()
						queue = append(queue, line)
						mu.Unlock()
						arrived.Signal()
					}),
					dst.OnRecv(w.After(40*time.Millisecond), func(time.Time, bool) { ops.Add(1); selectTimedOut() }),
					dst.OnDone(ctx, func() {}),
				)
				if ctx.Err() != nil {
					return
				}
			}
		})
		// The writer waits on the Cond, appends, fsyncs every third line,
		// and every fifth writes a snapshot: temp file, rename, directory
		// sync.
		w.Go(func() {
			for n := uint64(1); ; n++ {
				mu.Lock()
				for len(queue) == 0 {
					arrived.Wait()
				}
				line := queue[0]
				queue = queue[1:]
				mu.Unlock()
				if _, err := fmt.Fprintln(log, line); err != nil {
					d.mix(name+" write failed", n)
					continue
				}
				// Scratch files come and go with no directory sync.
				dst.WriteFile(fsys, fmt.Sprint("scratch", n%4), []byte(line), 0o644)
				fsys.Remove(fmt.Sprint("scratch", (n+2)%4))
				if n%3 == 0 {
					if err := log.Sync(); err != nil {
						d.mix(name+" fsync failed", n)
						fsyncFailed()
					}
				}
				if n%5 == 0 {
					err := dst.WriteFile(fsys, "snap.tmp", fmt.Appendf(nil, "%s %d", line, n), 0o644)
					if err == nil {
						err = fsys.Rename("snap.tmp", "snap")
					}
					if err == nil {
						err = dst.SyncDir(fsys, ".")
					}
					d.mix(fmt.Sprint(name, " snapshot ", err == nil), n)
					if err == nil {
						snapshotRenamed()
					}
				}
			}
		})
		// UDP: what each peer last said, under the RWMutex.
		pc, err := w.Net().ListenPacket("udp", name+":7001")
		if err == nil {
			w.Go(func() {
				buf := make([]byte, 64)
				for {
					n, from, err := pc.ReadFrom(buf)
					if err != nil {
						return
					}
					var v uint64
					fmt.Sscan(string(buf[:n]), &v)
					rw.Lock()
					heard[from.String()] = v
					rw.Unlock()
					d.mix(name+" heard "+from.String(), v)
					datagramArrived()
				}
			})
		}
		// A ticker hands turns over the unbuffered channel; an AfterFunc
		// sets a flag once; three workers run a fault point each round.
		ticker := w.NewTicker(9 * time.Millisecond)
		defer ticker.Stop()
		w.Go(func() {
			for turn := 0; ; turn++ {
				if _, ok := ticker.C.Recv(); !ok {
					return
				}
				tick.Send(turn)
			}
		})
		w.AfterFunc(time.Duration(10+w.Rand().IntN(40))*time.Millisecond, func() {
			once.Do(func() { flag.Store(true); afterFuncRan() })
		})
		for {
			turn, _ := tick.Recv()
			// Gossip: this turn's count to a peer drawn from the World's
			// stream (or, planted, another way).
			peers := others(name)
			to := peers[w.Rand().IntN(len(peers))]
			switch bug {
			case "wallclock":
				to = peers[int(time.Now().UnixNano()/1000)%len(peers)]
			case "wrongstream":
				to = peers[mrand.IntN(len(peers))]
			case "maporder":
				for p := range map[string]bool{peers[0]: true, peers[1]: true} {
					to = p
					break
				}
			}
			if pc != nil {
				pc.WriteTo(fmt.Appendf(nil, "%d", turn), udpAddr(to+":7001"))
			}
			// Readers of what was heard, in sorted order.
			rw.RLock()
			keys := make([]string, 0, len(heard))
			for k := range heard {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				d.mix(name+" knows "+k, heard[k])
			}
			rw.RUnlock()
			if turn%4 == 0 {
				var wg dst.WaitGroup
				for i := range 3 {
					wg.Go(w, func() {
						if err := dst.Do(w, name+".op", func() error { w.Sleep(time.Duration(w.Rand().IntN(3)) * time.Millisecond); return nil }); err != nil {
							d.mix(name+" op failed", uint64(i))
							pointFailed()
						}
						ops.Add(1)
					})
				}
				wg.Wait()
				d.mix(fmt.Sprint(name, " round, flag ", flag.Load()), uint64(ops.Load()))
			}
			if turn%7 == 0 {
				reply := call(w, to, fmt.Sprintf("%s turn %d", name, turn))
				d.mix(name+" asked "+to+": "+reply, uint64(w.Since(time.Unix(0, 0))))
				if reply != "" {
					hostAnswered()
				}
			}
		}
	}
}

func others(name string) []string {
	var out []string
	for _, n := range hosts {
		if n != name {
			out = append(out, n)
		}
	}
	return out
}

// udpAddr is a host:port as a net.Addr for WriteTo.
type udpAddr string

func (a udpAddr) Network() string { return "udp" }
func (a udpAddr) String() string  { return string(a) }
