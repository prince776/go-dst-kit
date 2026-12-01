//go:build unix

package dst_test

// The NotifyContext benchmarks are in a file of their own, named to sort
// last: Go runs benchmarks in file order, and once signal.NotifyContext
// has run, the runtime's signal watcher stays and an op run after it in
// the same process (Select: 285ns -> 360ns) measures slower.

import (
	"context"
	"os/signal"
	"syscall"
	"testing"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/realworld"
)

// ---- signal.NotifyContext + stop ----

func BenchmarkNotifyContextRaw(b *testing.B) {
	for i := 0; i < b.N; i++ {
		_, stop := signal.NotifyContext(context.Background(), syscall.SIGUSR2)
		stop()
	}
}

func BenchmarkNotifyContextReal(b *testing.B) {
	w := realworld.New(realworld.Options{})
	for i := 0; i < b.N; i++ {
		_, stop := dst.NotifyContext(w, context.Background(), syscall.SIGUSR2)
		stop()
	}
}
