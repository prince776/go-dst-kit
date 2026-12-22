package simdisk

import (
	"errors"
	"fmt"
	"os"
	"strings"
)

// ErrUnsupportedFlag is wrapped by the error OpenFile returns for a flag
// bit the simulated disk doesn't model (O_DIRECT, O_NOFOLLOW, ...),
// rather than ignoring it and simulating something else
// ([flags-rejected]).
var ErrUnsupportedFlag = errors.New("simdisk: open flag not modelled")

// modelledFlags are the bits OpenFile honours: the access mode, O_APPEND,
// O_CREATE, O_EXCL, O_TRUNC, and O_SYNC and O_DSYNC (each write is
// made durable before it returns, [o-sync]); plus ignoredFlags, which change
// nothing here.
const modelledFlags = os.O_RDONLY | os.O_WRONLY | os.O_RDWR | os.O_APPEND | os.O_CREATE |
	os.O_EXCL | os.O_TRUNC | os.O_SYNC | oDSYNC | ignoredFlags

// syncFlags make every write synchronous.
const syncFlags = os.O_SYNC | oDSYNC

// flagErr is the error for flag's bits outside modelledFlags, or nil.
func flagErr(flag int) error {
	bad := flag &^ modelledFlags
	if bad == 0 {
		return nil
	}
	var names []string
	rest := bad
	for _, n := range flagNames {
		if n.bit != 0 && rest&n.bit == n.bit {
			names = append(names, n.name)
			rest &^= n.bit
		}
	}
	if rest != 0 {
		names = append(names, fmt.Sprintf("%#x", rest))
	}
	return fmt.Errorf("%w: %s (flag bits %#x)", ErrUnsupportedFlag, strings.Join(names, "|"), bad)
}

type flagName struct {
	bit  int
	name string
}
