//go:build !unix

package dst

import "os"

func mmapRead(f *os.File) ([]byte, func() error, error) { return readAll(f) }
