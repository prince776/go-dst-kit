package faults_test

import (
	"fmt"

	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/fault/faults"
)

// The families name groups of built-in faults, to enable together.
func ExampleGray() {
	fmt.Println("gray:", faults.Gray())
	fmt.Println("disk:", faults.PowerLossEffects())
	fmt.Println("network:", faults.Network())
	m := fault.Enable("host.power-loss").Enable(faults.Gray()...)
	fmt.Println(m.Enables("disk.stall"), m.Enables("disk.torn"))
	// Output:
	// gray: [link.slow link.lossy link.heal-reset link.udp-block host.slow disk.slow disk.stall]
	// disk: [disk.torn disk.power-loss-in-io disk.holes disk.dirs-unordered]
	// network: [link.reset link.udp-loss link.udp-dup link.latency-spike]
	// true false
}
