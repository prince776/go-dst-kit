//go:build !linux

package main

import (
	"errors"
	"os"
)

// startWriteback needs Linux's sync_file_range: the oracle runs there.
func startWriteback(f *os.File, pg, pages int64) error {
	return errors.New("sync_file_range: the range mode runs on Linux only")
}

func syncAll() {}
