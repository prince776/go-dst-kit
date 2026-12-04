package dst_test

// The simulation's hot paths, one operation each, with allocations
// reported: a sleep (a timer event and its callback), a two-case select
// that blocks, and making a channel.

import (
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
)

func BenchmarkSleepSim(b *testing.B) {
	b.ReportAllocs()
	inSim(b, func(w *dst.World) {
		for i := 0; i < b.N; i++ {
			w.Sleep(time.Microsecond)
		}
	})
}

func onIntHot(int, bool) {}

func BenchmarkSelect2Sim(b *testing.B) {
	b.ReportAllocs()
	inSim(b, func(w *dst.World) {
		x, y := dst.MakeChan[int](w, 0), dst.MakeChan[int](w, 0)
		w.Go(func() {
			for i := 0; i < b.N; i++ {
				x.Send(i)
			}
		})
		for i := 0; i < b.N; i++ {
			dst.Select2(w, dst.OnRecv(x, onIntHot), dst.OnRecv(y, onIntHot))
		}
	})
}

var chanSink dst.Chan[int]

func BenchmarkMakeChanSim(b *testing.B) {
	b.ReportAllocs()
	inSim(b, func(w *dst.World) {
		for i := 0; i < b.N; i++ {
			chanSink = dst.MakeChan[int](w, 1)
			chanSink.Send(i) // a buffered channel holds a value
		}
	})
}
