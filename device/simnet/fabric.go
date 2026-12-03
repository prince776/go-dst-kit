package simnet

import "time"

// at runs fn at true time due (at once, if due has passed), within the
// simulation's step (sim.Env.After): fn must not block. The fabric's
// World runs on true time.
func (n *Network) at(due time.Duration, fn func()) { n.env.After(due-n.env.Elapsed(), fn) }
