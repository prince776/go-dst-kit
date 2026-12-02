//dst:simulated
package main

import "expvar"

func main() {
	expvar.NewInt("x") // fine: main registers once per process
}

func serve() {
	expvar.NewInt("y") // want `expvar.NewInt registers in a process-global registry outside init`
}
