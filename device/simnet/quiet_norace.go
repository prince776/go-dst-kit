//go:build !race

package simnet

// quietAppend is append(dst, src...): see quiet_race.go.
func quietAppend(dst, src []byte) []byte { return append(dst, src...) }
