package dsttest

// InProcessForTest is o run in the test's own process: for the kit's
// tests of other things whose TB isn't a test of this binary, or that read
// what their setup records (see Runner).
func InProcessForTest(o Options) Options {
	o.inProcess = true
	return o
}
