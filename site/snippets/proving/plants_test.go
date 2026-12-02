// #region plants
//go:build dstbugs

package proving_test

import (
	"testing"

	"github.com/prince776/go-dst-kit/dsttest"
)

func TestChecksCatchTheirBugs(t *testing.T) {
	dsttest.Plants(t, dsttest.Options{Seeds: 50, KeepGoing: true, Faults: dsttest.DefaultFaults()}, cluster, []dsttest.Plant{
		{Bug: "vote-twice", Checks: []string{"one vote per term"}, Why: "a node votes twice in a term"},
		{Bug: "ack-before-fsync", Checks: []string{"acknowledged writes survive"}, Seeds: 300},
	})
}

// #endregion plants

// cluster is the test's setup function, shared with its sweep.
func cluster(h *dsttest.Harness) {}
