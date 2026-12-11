//go:build !race

package simdisk

import "slices"

// quietClone and quietCopy are slices.Clone and copy: see quiet_race.go.
func quietClone(p []byte) []byte    { return slices.Clone(p) }
func quietCopy(dst, src []byte) int { return copy(dst, src) }
