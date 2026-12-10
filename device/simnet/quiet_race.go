//go:build race

package simnet

// quietAppend is append(dst, src...) in a loop the race detector doesn't
// see (go:norace; append and copy go through the runtime's instrumented
// slicecopy even there): the bytes a segment carries are the device's,
// moved between a task's Write and the loop's delivery, and every move
// would be a race the filter drops.
//
//go:norace
func quietAppend(dst, src []byte) []byte {
	n := len(dst)
	if n+len(src) > cap(dst) {
		nb := make([]byte, n, 2*(n+len(src)))
		for i := 0; i < n; i++ {
			nb[i] = dst[i]
		}
		dst = nb
	}
	dst = dst[:n+len(src)]
	for i, b := range src {
		dst[n+i] = b
	}
	return dst
}
