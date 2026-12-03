//go:build cgo

// Package cthread runs a Go function on a thread C created, as a C
// library's callback runs: for the kit's tests of goroutines it doesn't
// own ([foreign-caller-survives]). Only tests import it.
package cthread

/*
#include <errno.h>
#include <pthread.h>
#include <time.h>

// A signal ends a sleep early (EINTR), and the Go runtime signals its own
// threads to preempt them: one sent as the goroutine enters C lands here.
// So sleep again for what is left, until none is.
static void cthreadSleep(int us) {
	struct timespec left = { us / 1000000, (long)(us % 1000000) * 1000 };
	while (nanosleep(&left, &left) != 0 && errno == EINTR) {}
}

extern void cthreadCall(void);
static void* cthreadMain(void* arg) { cthreadCall(); return NULL; }
static void cthreadRun(void) { pthread_t t; pthread_create(&t, NULL, cthreadMain, NULL); pthread_join(t, NULL); }
*/
import "C"

import "sync"

// Available reports whether Run can run fn on a C thread (cgo is on).
const Available = true

var (
	mu sync.Mutex
	fn func()
)

//export cthreadCall
func cthreadCall() { fn() }

// Usleep sleeps in C for us microseconds, and no less whatever signals
// arrive: a goroutine in a cgo call for that long.
func Usleep(us int) { C.cthreadSleep(C.int(us)) }

// Run runs f on a new thread C creates, and waits for it.
func Run(f func()) {
	mu.Lock()
	defer mu.Unlock()
	fn = f
	C.cthreadRun()
}
