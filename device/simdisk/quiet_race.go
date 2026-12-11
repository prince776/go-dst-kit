//go:build race

package simdisk

// quietClone and quietCopy are slices.Clone and copy in loops the race
// detector doesn't see (go:norace): a Write's and a Read's buffer is the
// program's, and its side of the hand-off is recorded once, on the
// caller's goroutine, by dst.DeviceReads and dst.DeviceWrote (the race
// POC's boundary fix). A recorded device-side access of the same bytes
// would be a report the filter drops, and the detector forgets a word's
// earlier accesses once it reports on it.
//
//go:norace
func quietClone(p []byte) []byte {
	out := make([]byte, len(p))
	for i, b := range p {
		out[i] = b
	}
	return out
}

//go:norace
func quietCopy(dst, src []byte) int {
	n := min(len(dst), len(src))
	for i := 0; i < n; i++ {
		dst[i] = src[i]
	}
	return n
}
