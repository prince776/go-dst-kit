package store

import "time"

// stamp is the escape the migration guide's dstlint run reports.
func stamp() int64 {
	return time.Now().UnixNano()
}

var _ = stamp
