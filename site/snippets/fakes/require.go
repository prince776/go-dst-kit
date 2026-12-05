package fakes

import "github.com/prince776/go-dst-kit/dsttest"

// Requiring what the runner records: Sometimes declares it, and its
// marker goes unused (the runner counts each firing).
func requireSetup(h *dsttest.Harness) {
	// #region require-point
	h.Sometimes("point objstore.put: fail-after") // some seed must lose a put's reply
	// #endregion require-point
	// #region require-buggify
	h.Sometimes("buggify tiny-batch") // some seed must take the path
	// #endregion require-buggify
}

var _ = requireSetup
