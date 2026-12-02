// Command norealworld is a program that never imports realworld, as a
// library's user may not: dst.Or(nil) must still be the real World, with
// the os filesystem and network ([real-without-realworld]). It prints
// "ok", or what failed.
package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/prince776/go-dst-kit/dst"
)

func main() {
	if err := run(); err != nil {
		fmt.Println("FAIL:", err)
		os.Exit(1)
	}
	fmt.Println("ok")
}

func run() (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v", r)
		}
	}()
	w := dst.Or(nil)
	if dst.Simulated(w) || w != dst.Current() {
		return fmt.Errorf("Or(nil) isn't the real World")
	}
	dir, err := os.MkdirTemp("", "norealworld")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	name := filepath.Join(dir, "f")
	if err := dst.WriteFile(w.FS(), name, []byte("on disk"), 0o644); err != nil {
		return fmt.Errorf("FS: %v", err)
	}
	if b, err := os.ReadFile(name); err != nil || string(b) != "on disk" {
		return fmt.Errorf("the file isn't on the OS's disk: %q %v", b, err)
	}
	ln, err := w.Net().Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("Net: %v", err)
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err == nil {
			io.Copy(c, c)
			c.Close()
		}
	}()
	c, err := w.Net().Dial("tcp", ln.Addr().String())
	if err != nil {
		return fmt.Errorf("Dial: %v", err)
	}
	defer c.Close()
	c.Write([]byte("echo"))
	b := make([]byte, 4)
	if _, err := io.ReadFull(c, b); err != nil || string(b) != "echo" {
		return fmt.Errorf("echo over the OS's network: %q %v", b, err)
	}
	return nil
}
