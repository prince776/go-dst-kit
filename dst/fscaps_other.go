//go:build !unix

package dst

import "os"

func freeSpace(string) (uint64, bool) { return 0, false }

func mmapRead(f *os.File) ([]byte, func() error, error) { return readAll(f) }
