// Package dsttest is a stub of the runner for the tests.
package dsttest

import "testing"

type Options struct{ Seeds int }

type Report struct{}

func (r Report) Failed() bool { return false }
func (r Report) Seeds() int   { return 0 }

type Harness struct{}

func (h *Harness) Go(fn func())                                     {}
func (h *Harness) Note(key string, value any)                       {}
func (h *Harness) Count(name string) int                            { return 0 }
func (h *Harness) Fail(err error)                                   {}
func Run(t testing.TB, opts Options, setup func(h *Harness)) Report { return Report{} }
func Sweep(opts Options, setup func(h *Harness)) Report             { return Report{} }
func Explore(opts Options, setup func(h *Harness)) Report           { return Report{} }

type Plant struct{ Bug string }

func Plants(t *testing.T, opts Options, setup func(h *Harness), plants []Plant) {}
func RunSeed(seed uint64, opts Options, setup func(h *Harness)) Report {
	return Report{}
}

type Runner struct{}

func NewRunner(opts Options) *Runner                { return &Runner{} }
func (r *Runner) Run(setup func(h *Harness)) Report { return Report{} }
