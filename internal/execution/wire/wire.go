// Package wire is the protocol between a coordinator and its worker
// processes: JSON lines, one message each, versioned.
//
// A worker reads jobs on one pipe and writes messages on another:
//
//	worker:      hello {v, pid}               once, first
//	coordinator: job   {id, body}             any number
//	worker:      done  {id, body, usage}      one per job, in order
//	coordinator: bye                          the worker exits
//
// A worker that ends (exits, or dies) with a job outstanding has crashed
// on that job: there is no message for it, the coordinator sees the end
// of the pipe. Bodies are opaque here (the caller's encoding).
package wire

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"sync"
)

// Version names this protocol; a worker of another version is refused.
const Version = "dsttest-wire/1"

// Message types.
const (
	Hello = "hello"
	Job   = "job"
	Done  = "done"
	Bye   = "bye"
)

// Msg is one message.
type Msg struct {
	Type  string `json:"t"`
	V     string `json:"v,omitempty"`   // hello: the protocol version
	PID   int    `json:"pid,omitempty"` // hello: the worker's process
	Tag   string `json:"tag,omitempty"` // hello: what the worker serves (the coordinator checks it)
	ID    uint64 `json:"id,omitempty"`  // job, done
	Body  []byte `json:"body,omitempty"`
	Usage *Usage `json:"usage,omitempty"` // done: the worker after the job
}

// Usage is what a worker holds after a job, for its budget: the
// goroutines its runs left parked for good and how many runs left any,
// its heap, the jobs it has done, and the caller's process-wide counters.
type Usage struct {
	Parked     int64            `json:"parked,omitempty"`
	ParkedRuns int64            `json:"parked_runs,omitempty"`
	Heap       uint64           `json:"heap,omitempty"`
	Jobs       int              `json:"jobs,omitempty"`
	Counters   map[string]int64 `json:"counters,omitempty"`
	// Races is how many data races the race detector has reported in the
	// worker (a -race build), counting the job's.
	Races int `json:"races,omitempty"`
	// Poisoned: the worker can't serve another job soundly (a job failed
	// the test's own *testing.T, which stays failed in it; race
	// detection reported a race it keeps, whose stacks the race runtime
	// won't report again in the process), so it is replaced whatever its
	// budget.
	Poisoned bool `json:"poisoned,omitempty"`
}

// Writer writes messages; safe for concurrent use.
type Writer struct {
	mu  sync.Mutex
	enc *json.Encoder
}

func NewWriter(w io.Writer) *Writer { return &Writer{enc: json.NewEncoder(w)} }

func (w *Writer) Send(m Msg) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.enc.Encode(m)
}

// Reader reads messages.
type Reader struct{ dec *json.Decoder }

func NewReader(r io.Reader) *Reader {
	return &Reader{dec: json.NewDecoder(bufio.NewReaderSize(r, 1<<16))}
}

// Next reads the next message: io.EOF at the end of the pipe.
func (r *Reader) Next() (Msg, error) {
	var m Msg
	err := r.dec.Decode(&m)
	if err == io.ErrUnexpectedEOF {
		err = io.EOF // a writer that died mid-message
	}
	return m, err
}

// CheckHello checks that m is a hello of this version.
func CheckHello(m Msg) error {
	if m.Type != Hello {
		return fmt.Errorf("wire: the worker's first message is %q, not a hello", m.Type)
	}
	if m.V != Version {
		return fmt.Errorf("wire: the worker speaks %q, the coordinator %q", m.V, Version)
	}
	return nil
}
