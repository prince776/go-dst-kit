//go:build !race

package simnet

// quietAppend is append(dst, src...): see quiet_race.go.
func quietAppend(dst, src []byte) []byte { return append(dst, src...) }

// quietCopy is copy(dst, src): see quiet_race.go.
func quietCopy(dst, src []byte) int { return copy(dst, src) }
