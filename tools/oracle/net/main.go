// Command rto is one end of the retransmission-timeout measurement (see
// rto.sh): rto.py, ported.
//
//	rto serve ADDR PORT          accept one connection, echo the first
//	                             message, then hold the socket open
//	rto send ADDR PORT READY GO  connect, exchange one message so the
//	                             kernel has a round-trip time, touch READY,
//	                             wait for GO to exist (the caller cuts the
//	                             path in between), write once and read
//
// The sender prints, tab-separated: what the blocked read returned and
// after how many seconds, then what a second read and a second write
// return.
package main

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"syscall"
	"time"
)

// errnoName names an error as Python's errno.errorcode would.
func errnoName(err error) string {
	for _, e := range []struct {
		errno error
		name  string
	}{
		{syscall.ETIMEDOUT, "ETIMEDOUT"},
		{syscall.EHOSTUNREACH, "EHOSTUNREACH"},
		{syscall.ECONNRESET, "ECONNRESET"},
		{syscall.EPIPE, "EPIPE"},
		{syscall.ECONNREFUSED, "ECONNREFUSED"},
		{syscall.EHOSTDOWN, "EHOSTDOWN"},
		{syscall.ENETUNREACH, "ENETUNREACH"},
	} {
		if errors.Is(err, e.errno) {
			return e.name
		}
	}
	var en syscall.Errno
	if errors.As(err, &en) {
		return strconv.Itoa(int(en))
	}
	return err.Error()
}

func serve(addr, port string) error {
	ln, err := net.Listen("tcp", net.JoinHostPort(addr, port))
	if err != nil {
		return err
	}
	c, err := ln.Accept()
	if err != nil {
		return err
	}
	buf := make([]byte, 16)
	n, err := c.Read(buf)
	if err != nil {
		return err
	}
	if _, err := c.Write(buf[:n]); err != nil {
		return err
	}
	time.Sleep(86400 * time.Second)
	return nil
}

// attempt is one socket operation: "eof" at the end of the stream, "ok"
// for data or a written byte, the errno name otherwise.
func attempt(f func() (int, error)) string {
	n, err := f()
	if err == io.EOF {
		return "eof"
	}
	if err != nil {
		return errnoName(err)
	}
	if n == 0 {
		return "eof"
	}
	return "ok"
}

func send(addr, port, ready, gofile string) error {
	c, err := net.Dial("tcp", net.JoinHostPort(addr, port))
	if err != nil {
		return err
	}
	if _, err := c.Write([]byte("hello")); err != nil {
		return err
	}
	if _, err := c.Read(make([]byte, 16)); err != nil {
		return err
	}
	if err := os.WriteFile(ready, nil, 0o644); err != nil {
		return err
	}
	for !existsFile(gofile) {
		time.Sleep(50 * time.Millisecond)
	}
	start := time.Now()
	if _, err := c.Write([]byte("into the void")); err != nil {
		return err
	}
	first := attempt(func() (int, error) { return c.Read(make([]byte, 16)) })
	took := time.Since(start).Seconds()
	again := attempt(func() (int, error) { return c.Read(make([]byte, 16)) })
	write := attempt(func() (int, error) { return c.Write([]byte("more")) })
	fmt.Printf("%s\t%.1f\t%s\t%s\n", first, took, again, write)
	return nil
}

func existsFile(name string) bool {
	_, err := os.Stat(name)
	return err == nil
}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: rto serve ADDR PORT | send ADDR PORT READY GO")
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "serve":
		if len(os.Args) != 4 {
			fmt.Fprintln(os.Stderr, "usage: rto serve ADDR PORT")
			os.Exit(2)
		}
		err = serve(os.Args[2], os.Args[3])
	case "send":
		if len(os.Args) != 6 {
			fmt.Fprintln(os.Stderr, "usage: rto send ADDR PORT READY GO")
			os.Exit(2)
		}
		err = send(os.Args[2], os.Args[3], os.Args[4], os.Args[5])
	default:
		fmt.Fprintln(os.Stderr, "usage: rto serve ADDR PORT | send ADDR PORT READY GO")
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "rto:", err)
		os.Exit(1)
	}
}
