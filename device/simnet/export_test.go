package simnet

// Held is how many connection directions and dials the network holds.
func (n *Network) Held() (pipes, dials int) { return len(n.pipes), len(n.dials) }
