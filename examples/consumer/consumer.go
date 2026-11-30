// Package consumer is a queue consumer that shuts down gracefully: a
// broker holds a log of messages and the consumer group's committed
// offset; a worker fetches a batch from the offset, processes each
// message (an effect the broker records), and then commits the batch's
// end. Ordinary Go (goroutines, TCP, a signal context) written against a
// dst.World.
//
// Delivery is at least once: a worker that dies mid-batch hasn't
// committed it, so the batch is fetched and processed again. On SIGTERM
// (a rolling deploy, a scale-in) the worker finishes the batch in hand,
// commits it and exits, so the next worker starts after it; if it takes
// longer than the grace period it is killed, and the batch is redone.
//
// Bugs plants the classic mistake; the test shows process.terminate
// catches it, and that kills and power loss alone can't.
//
// Verified:
//   - [every-message-processed] Every message the broker logged is
//     processed at least once by the end of the recovery phase, under
//     process.terminate, kills, power loss and partitions.
//
// Depends on: dst
//
//dst:simulated
package consumer

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/prince776/go-dst-kit/dst"
)

// Bugs are planted mistakes.
type Bugs struct {
	// CommitOnShutdown makes the worker, on SIGTERM, commit the whole
	// batch it fetched and exit at once ("we're shutting down: mark it
	// done"), dropping the messages it hadn't processed yet.
	CommitOnShutdown bool
}

// BatchSize is how many messages a fetch returns at most.
const BatchSize = 10

// Broker is the message log, the committed offset and the processed
// messages (the effect a worker's processing has).
type Broker struct {
	w         *dst.World
	mu        dst.Mutex
	produced  int // messages 1..produced are in the log
	committed int // the group's offset: messages 1..committed are done
	processed map[int]bool
}

// NewBroker returns an empty broker.
func NewBroker(w *dst.World) *Broker { return &Broker{w: w, processed: map[int]bool{}} }

// Produce appends n messages to the log.
func (b *Broker) Produce(n int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.produced += n
}

// Unprocessed lists the logged messages no worker has processed.
func (b *Broker) Unprocessed() []int {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []int
	for id := 1; id <= b.produced; id++ {
		if !b.processed[id] {
			out = append(out, id)
		}
	}
	return out
}

// Committed is the group's offset.
func (b *Broker) Committed() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.committed
}

func (b *Broker) handle(cmd, arg string) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	n, _ := strconv.Atoi(arg)
	switch cmd {
	case "FETCH": // the batch from the committed offset: "FROM TO"
		return fmt.Sprintf("%d %d", b.committed, min(b.produced, b.committed+n))
	case "PROCESS":
		b.processed[n] = true
	case "COMMIT":
		b.committed = max(b.committed, n)
	}
	return "ok"
}

// Serve answers one request per connection.
func (b *Broker) Serve(ln net.Listener) error {
	for {
		c, err := ln.Accept()
		if err != nil {
			return err
		}
		b.w.Go(func() {
			defer c.Close()
			line, err := bufio.NewReader(c).ReadString('\n')
			if err != nil {
				return
			}
			cmd, arg, _ := strings.Cut(strings.TrimSpace(line), " ")
			fmt.Fprintf(c, "%s\n", b.handle(cmd, arg))
		})
	}
}

// Worker consumes the broker's log.
type Worker struct {
	w      *dst.World
	broker string
	bugs   Bugs
	// Work is how long processing one message takes.
	Work time.Duration
}

// NewWorker returns a worker of the broker at addr.
func NewWorker(w *dst.World, broker string, bugs Bugs) *Worker {
	return &Worker{w: w, broker: broker, bugs: bugs, Work: 5 * time.Millisecond}
}

// Start runs the worker until SIGTERM: its process exits when Run returns.
func (wk *Worker) Start() {
	ctx, stop := dst.NotifyContext(wk.w, context.Background(), syscall.SIGTERM)
	wk.w.GoNamed("worker", func() {
		defer stop()
		wk.Run(ctx)
	})
}

// Run fetches, processes and commits batches until ctx is done, then
// returns, its batch done.
func (wk *Worker) Run(ctx context.Context) {
	for ctx.Err() == nil {
		reply, err := wk.call("FETCH", BatchSize)
		if err != nil {
			wk.w.Sleep(20 * time.Millisecond)
			continue
		}
		var from, to int
		fmt.Sscan(reply, &from, &to)
		if from == to {
			wk.w.Sleep(20 * time.Millisecond)
			continue
		}
		for id := from + 1; id <= to; id++ {
			if wk.bugs.CommitOnShutdown && ctx.Err() != nil {
				break // shutting down: the batch is marked done below
			}
			wk.mustCall("PROCESS", id) // a SIGTERM doesn't stop the batch in hand
			wk.w.Sleep(wk.Work)
		}
		wk.mustCall("COMMIT", to)
	}
}

// mustCall retries a request until the broker answers: the worker's
// effects and commits aren't optional (a kill ends it, and the batch is
// redone).
func (wk *Worker) mustCall(cmd string, n int) {
	for {
		if _, err := wk.call(cmd, n); err == nil {
			return
		}
		wk.w.Sleep(20 * time.Millisecond)
	}
}

// call sends one request with a timeout.
func (wk *Worker) call(cmd string, n int) (string, error) {
	ctx, cancel := dst.WithTimeout(wk.w, context.Background(), 200*time.Millisecond)
	defer cancel()
	c, err := wk.w.Net().DialContext(ctx, "tcp", wk.broker)
	if err != nil {
		return "", err
	}
	defer c.Close()
	c.SetDeadline(wk.w.Now().Add(200 * time.Millisecond))
	if _, err := fmt.Fprintf(c, "%s %d\n", cmd, n); err != nil {
		return "", err
	}
	line, err := bufio.NewReader(c).ReadString('\n')
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(line), nil
}
