// Package scope is the rule for which packages are simulated code
// ([respects-opt-in]), used by dstlint and its cmd/dstlint driver.
package scope

// InScope is the rule for which packages are simulated code, given
// whether any of a package's files has a //dst:real comment, any has a
// //dst:simulated comment, and any of its non-test files imports dst:
// //dst:real opts a package out; otherwise it is in if it is marked or
// imports dst.
func InScope(real, marked, importsDst bool) bool {
	return !real && (marked || importsDst)
}
