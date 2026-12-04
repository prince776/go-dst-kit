package check_test

import (
	"fmt"
	"maps"
	"time"

	"github.com/prince776/go-dst-kit/dsttest/check"
)

func kvPut(client int, call, ret time.Duration, val string) check.Op[check.KVInput, check.KVOutput] {
	return check.Op[check.KVInput, check.KVOutput]{Client: client, Call: call, Return: ret,
		Input: check.KVInput{Op: check.KVPut, Key: "x", Value: val}}
}

func kvGet(client int, call, ret time.Duration, val string) check.Op[check.KVInput, check.KVOutput] {
	return check.Op[check.KVInput, check.KVOutput]{Client: client, Call: call, Return: ret,
		Input: check.KVInput{Op: check.KVGet, Key: "x"}, Output: check.KVOutput{Value: val, Found: val != ""}}
}

// Linearizable checks a history of client operations against a model:
// is there an order of them, each placed between its call and its return,
// in which every read sees the latest write? Here client 1 reads the old
// value after client 0's write of the new one had returned: a stale read.
func ExampleLinearizable() {
	ms := time.Millisecond
	ok := []check.Op[check.KVInput, check.KVOutput]{
		kvPut(0, 0, 2*ms, "a"),
		kvPut(0, 3*ms, 5*ms, "b"),
		kvGet(1, 4*ms, 6*ms, "a"), // overlaps the write of b: a is still allowed
	}
	stale := []check.Op[check.KVInput, check.KVOutput]{
		kvPut(0, 0, 2*ms, "a"),
		kvPut(0, 3*ms, 5*ms, "b"),
		kvGet(1, 6*ms, 7*ms, "a"), // called after b returned: must see b
	}
	fmt.Println(check.Linearizable(check.KVModel(), ok, check.Options{}).Verdict)
	fmt.Println(check.Linearizable(check.KVModel(), stale, check.Options{}).Verdict)
	// Output:
	// linearizable
	// violation
}

// An operation whose outcome the client never learned (a timeout) is
// Unknown: it may have taken effect at any time after its call, or never.
func ExampleOp_unknown() {
	ms := time.Millisecond
	timedOut := kvPut(0, 0, 0, "b")
	timedOut.Unknown = true
	history := []check.Op[check.KVInput, check.KVOutput]{
		kvPut(0, 0, 1*ms, "a"),
		timedOut,
		kvGet(1, 10*ms, 11*ms, "b"), // the timed-out write landed after all
		kvGet(1, 12*ms, 13*ms, "b"),
	}
	fmt.Println(check.Linearizable(check.KVModel(), history, check.Options{}).Verdict)
	// Output:
	// linearizable
}

// Prefix checks a recovery: after a crash, the store's state must be the
// state after some first s of its writes, and no fewer than were durable.
// Here the store lost a write it had acknowledged as durable.
func ExamplePrefix() {
	type state = map[string]string
	apply := func(s state, kv [2]string) state {
		next := maps.Clone(s)
		next[kv[0]] = kv[1]
		return next
	}
	p := check.NewPrefix(state{}, apply, maps.Equal[state])
	for _, kv := range [][2]string{{"a", "1"}, {"b", "2"}, {"c", "3"}} {
		id := p.Invoke("put "+kv[0], kv)
		p.Ack(id, true) // acknowledged, durable
	}
	recovered := state{"a": "1"} // what the store has after the crash
	_, err := p.Recover(recovered, p.Durable())
	fmt.Println(err)
	// Output:
	// lost durable writes: the recovered state is the first 1 writes, but the first 3 were durable (lost: put b, put c)
}
