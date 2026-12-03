package simnet

// Held is how many connection directions and dials the network holds.
func (n *Network) Held() (pipes, dials int) { return len(n.pipes), len(n.dials) }

// Partition and Partitioned are the package's tests' view of blocks.
func (n *Network) Partition(a, b []string) { n.partition(a, b) }
func (n *Network) Partitioned() bool       { return n.partitioned() }
