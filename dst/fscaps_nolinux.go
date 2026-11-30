//go:build !linux

package dst

import "os"

func fdatasync(f *os.File) error { return f.Sync() }

func preallocate(*os.File, int64, int64) error { return nil }
