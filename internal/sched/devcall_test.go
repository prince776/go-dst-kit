//go:build race

package sched_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/devmark"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

// Verifies: [race-dev-depth]
// Fails if: DevInside differs from the expected answer at any point of a
// program that nests device calls, calls the program back from inside
// one (ProgEnter, ProgLeave), panics out of one, and lets another task
// run while it is inside one; or a device call with no task running
// counts anything. Each point is checked both ways (inside and outside).
func TestDevDepth(t *testing.T) {
	s := simworld.New(simworld.Options{Seed: 1})
	s.Machine("a")
	sc := s.S
	if sc.DevEnter() != nil || sc.DevInside() {
		t.Fatal("a device call with no task running counted")
	}
	var got []string
	at := func(label string) { got = append(got, fmt.Sprintf("%s=%v", label, sc.DevInside())) }
	r := s.Run(func(w *dst.World) {
		at("start")
		devmark.Call(sc, func() {
			at("call")
			w.Go(func() { at("other task") })
			w.Sleep(time.Millisecond) // the other task runs while this one is inside
			devmark.Call(sc, func() {
				at("nested")
				d := sc.ProgEnter()
				at("callback")
				devmark.Call(sc, func() { at("callback's call") })
				at("callback after its call")
				sc.ProgLeave(d)
				at("back from callback")
			})
			at("nested ended")
		})
		at("call ended")
		func() {
			defer func() { recover() }()
			devmark.Call(sc, func() { at("panicking"); panic("device bug") })
		}()
		at("after panic")
	})
	s.Release()
	if r.Err != nil {
		t.Fatal(r.Err)
	}
	want := "start=false call=true other task=false nested=true callback=false callback's call=true callback after its call=false " +
		"back from callback=true nested ended=true call ended=false panicking=true after panic=false"
	if g := strings.Join(got, " "); g != want {
		t.Errorf("device-call depth:\n got %s\nwant %s", g, want)
	}
}
