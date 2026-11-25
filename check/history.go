package check

import "time"

// History records client operations as a simulation runs, for
// Linearizable.
//
// Each operation ends in one of three ways:
//   - Return: the client saw the result. The output is known.
//   - Fail: the client learned that it definitely did not happen (for
//     example "not the leader, nothing was proposed"). It is left out of
//     the history.
//   - Abandon (timeout), or no ending before the run ends: the outcome is
//     unknown. It may still take effect later.
//
// The first ending counts. A reply that arrives after Abandon is ignored,
// because the client has stopped waiting for it.
//
// Verified:
//   - [first-ending-wins] Only the first Return, Fail or Abandon of an
//     operation affects Ops.
//   - [unfinished-is-unknown] An operation that was invoked and never
//     returned or failed appears in Ops with Unknown set.
//   - [failed-is-absent] A failed operation doesn't appear in Ops.
type History[I, O any] struct {
	ops   []Op[I, O]
	state []historyState
}

type historyState uint8

const (
	opOpen historyState = iota
	opReturned
	opFailed
	opAbandoned
)

// Invoke records that client invoked in at time at, and returns an id for
// the operation.
func (h *History[I, O]) Invoke(client int, in I, at time.Duration) int {
	h.ops = append(h.ops, Op[I, O]{Client: client, Input: in, Call: at})
	h.state = append(h.state, opOpen)
	return len(h.ops) - 1
}

// Return records that operation id completed with out at time at. It
// reports whether this was the operation's first ending.
func (h *History[I, O]) Return(id int, out O, at time.Duration) bool {
	if h.state[id] != opOpen {
		return false
	}
	h.state[id] = opReturned
	h.ops[id].Output = out
	h.ops[id].Return = at
	return true
}

// Fail records that operation id definitely did not take effect.
func (h *History[I, O]) Fail(id int) bool {
	if h.state[id] != opOpen {
		return false
	}
	h.state[id] = opFailed
	return true
}

// Abandon records that the client stopped waiting for operation id. Its
// outcome is unknown.
func (h *History[I, O]) Abandon(id int) bool {
	if h.state[id] != opOpen {
		return false
	}
	h.state[id] = opAbandoned
	return true
}

// Len is the number of operations invoked.
func (h *History[I, O]) Len() int { return len(h.ops) }

// Ops returns the history for Linearizable.
func (h *History[I, O]) Ops() []Op[I, O] {
	out := make([]Op[I, O], 0, len(h.ops))
	for i, op := range h.ops {
		switch h.state[i] {
		case opFailed:
			continue
		case opOpen, opAbandoned:
			op.Unknown = true
			op.Return = 0
		}
		out = append(out, op)
	}
	return out
}
