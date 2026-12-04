package simdisk_test

import (
	"fmt"
	"os"
	"testing"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

// BenchmarkCrash is one power loss of a disk holding size bytes, synced,
// across files files, with one unsynced 4 KiB write pending (so the
// crash has something to decide): its time and bytes per crash.
func BenchmarkCrash(b *testing.B) {
	for _, c := range []struct{ size, files int }{{1 << 20, 16}, {16 << 20, 16}, {64 << 20, 256}} {
		for _, ordered := range []bool{false, true} {
			b.Run(fmt.Sprintf("%dMiB/%dfiles/ordered=%v", c.size>>20, c.files, ordered), func(b *testing.B) {
				o := testOpts{Ordered: ordered, HoleProb: 0.5}
				sim := newSim(1, o)
				m := sim.AddMachine("disk", simworld.MachineOptions{Disk: o.disk()})
				res := sim.Run(func(w *dst.World) {
					fsys := m.World.FS()
					chunk := make([]byte, c.size/c.files)
					for i := range c.files {
						f, err := fsys.OpenFile(fmt.Sprint("f", i), os.O_CREATE|os.O_RDWR, 0o644)
						if err != nil {
							b.Fatal(err)
						}
						f.Write(chunk)
						f.Sync()
						f.Close()
					}
					if d, err := fsys.OpenFile(".", os.O_RDONLY, 0); err == nil {
						d.Sync()
						d.Close()
					}
					disk := m.SimDisk(0)
					page := make([]byte, 4096)
					b.ReportAllocs()
					b.ResetTimer()
					for i := 0; i < b.N; i++ {
						b.StopTimer()
						f, err := fsys.OpenFile(fmt.Sprint("f", i%c.files), os.O_RDWR, 0)
						if err == nil {
							f.Write(page)
						}
						b.StartTimer()
						disk.Crash()
					}
				})
				if res.Err != nil {
					b.Fatal(res.Err)
				}
			})
		}
	}
}
