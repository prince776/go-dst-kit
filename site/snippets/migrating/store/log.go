package store

import "time"

// stamp is the escape the migration guide's dstlint run reports.
func stamp() int64 {
	return time.Now().UnixNano()
}

var _ = stamp

// stamp is the "before" side of the guide's Step 3, kept on purpose: don't
// fix or excuse it, or the guide's output stops being real (and keep its
// line where it is: the output names it). The page doesn't include this
// file.
