package wire

import (
	"bytes"
	"io"
	"reflect"
	"testing"
)

// Fails if: reading messages from any bytes panics or doesn't end at the
// stream's end (every byte is read once: at most one message per byte);
// or a message that was read doesn't write and read back as itself; or
// CheckHello accepts a message that isn't a hello of this version.
func FuzzReader(f *testing.F) {
	var ok bytes.Buffer
	w := NewWriter(&ok)
	w.Send(Msg{Type: Hello, V: Version, PID: 7, Tag: "tag"})
	w.Send(Msg{Type: Job, ID: 1, Body: []byte("body")})
	w.Send(Msg{Type: Done, ID: 1, Body: []byte{0, 255}, Usage: &Usage{Parked: 3, Heap: 9, Jobs: 1, Counters: map[string]int64{"c": 2}, Races: 1}})
	w.Send(Msg{Type: Bye})
	f.Add(ok.Bytes())
	f.Add([]byte(`{"t":"done","id":`))
	f.Add([]byte("this is not a message\n"))
	f.Add([]byte(`{"t":"hello","v":"dsttest-wire/0"}{"t":1}`))
	f.Add([]byte(`{"t":"done","body":"not base64!"}` + "\n" + `null` + "\n" + `[]`))
	f.Fuzz(func(t *testing.T, data []byte) {
		r := NewReader(bytes.NewReader(data))
		for n := 0; ; n++ {
			m, err := r.Next()
			if err != nil {
				return // io.EOF, or what isn't a message: the reader's caller ends the worker
			}
			if n > len(data) {
				t.Fatalf("more messages (%d) than bytes (%d)", n, len(data))
			}
			if CheckHello(m) == nil && (m.Type != Hello || m.V != Version) {
				t.Fatalf("CheckHello accepts %+v", m)
			}
			var b bytes.Buffer
			if err := NewWriter(&b).Send(m); err != nil {
				t.Fatalf("a message that was read can't be sent: %v: %+v", err, m)
			}
			m2, err := NewReader(&b).Next()
			if err != nil && err != io.EOF || !same(m, m2) {
				t.Fatalf("a message changed on the way through Send and Next (%v):\n was %+v\n now %+v", err, m, m2)
			}
		}
	})
}

// same compares messages with nil and empty bodies and counters alike
// (omitempty doesn't keep the difference).
func same(a, b Msg) bool {
	if len(a.Body) == 0 && len(b.Body) == 0 {
		a.Body, b.Body = nil, nil
	}
	for _, m := range []*Msg{&a, &b} {
		if m.Usage != nil && len(m.Usage.Counters) == 0 {
			u := *m.Usage
			u.Counters = nil
			m.Usage = &u
		}
	}
	return reflect.DeepEqual(a, b)
}
