package simnet

import (
	"bytes"
	"fmt"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/sim"
)

type pkt struct {
	from, to uint64
	p        []byte
	at       time.Duration
}

func newNet(seed uint64, n int, o Options) (*sim.Loop, *Net, *[]pkt) {
	l := sim.NewLoop()
	var got []pkt
	nw := New(l, sim.NewRand(seed), n, o, func(from, to uint64, p []byte) {
		got = append(got, pkt{from, to, p, l.Now()})
	})
	return l, nw, &got
}

func TestLaw_DeliversACopy(t *testing.T) {
	l, nw, got := newNet(1, 2, Options{MinLatency: time.Millisecond, MeanLatency: 5 * time.Millisecond})
	buf := []byte("hello")
	nw.Endpoint(1).Send(2, buf)
	buf[0] = 'J' // the sender reuses its buffer
	for l.Step() {
	}
	if len(*got) != 1 || !bytes.Equal((*got)[0].p, []byte("hello")) || (*got)[0].from != 1 || (*got)[0].to != 2 {
		t.Fatalf("delivered %+v, want one copy of hello from 1 to 2", *got)
	}
}

func TestLaw_LatencyBounds(t *testing.T) {
	for seed := range uint64(50) {
		l, nw, got := newNet(seed, 3, Options{MinLatency: 7 * time.Millisecond, MeanLatency: 20 * time.Millisecond, DupProb: 0.3})
		sentAt := map[string]time.Duration{}
		for i := range 100 {
			l.At(time.Duration(i)*time.Millisecond, func() {
				p := []byte(fmt.Sprint(i))
				sentAt[string(p)] = l.Now()
				nw.Send(1, 2, p)
			})
		}
		for l.Step() {
		}
		for _, d := range *got {
			if d.at-sentAt[string(d.p)] < 7*time.Millisecond {
				t.Fatalf("seed %d: packet delivered after %v, before MinLatency", seed, d.at-sentAt[string(d.p)])
			}
		}
	}
}

func TestLaw_PartitionDrops(t *testing.T) {
	for _, sym := range []bool{true, false} {
		l, nw, got := newNet(3, 3, Options{MinLatency: 10 * time.Millisecond, MeanLatency: 10 * time.Millisecond})
		nw.Send(1, 2, []byte("in-flight")) // arrives at 10ms
		l.At(5*time.Millisecond, func() { nw.Partition([]uint64{1}, sym) })
		l.At(6*time.Millisecond, func() {
			nw.Send(1, 2, []byte("during"))
			nw.Send(2, 1, []byte("reverse"))
			nw.Send(2, 3, []byte("other"))
		})
		for l.Step() {
		}
		delivered := map[string]bool{}
		for _, d := range *got {
			delivered[string(d.p)] = true
		}
		if delivered["in-flight"] || delivered["during"] {
			t.Fatalf("symmetric=%v: a packet crossed the partition from 1: %v", sym, delivered)
		}
		if !delivered["other"] {
			t.Fatalf("symmetric=%v: traffic between unpartitioned nodes was dropped", sym)
		}
		if delivered["reverse"] == sym {
			t.Fatalf("symmetric=%v: reverse direction delivered=%v", sym, delivered["reverse"])
		}
		if !nw.Partitioned() {
			t.Fatal("Partitioned() = false during a partition")
		}
	}
}

func TestLaw_HealRestores(t *testing.T) {
	l, nw, got := newNet(4, 2, Options{})
	nw.Partition([]uint64{1}, true)
	nw.Block(2, 1)
	nw.Heal()
	if nw.Partitioned() {
		t.Fatal("Partitioned() after Heal")
	}
	nw.Send(1, 2, []byte("a"))
	nw.Send(2, 1, []byte("b"))
	for l.Step() {
	}
	if len(*got) != 2 {
		t.Fatalf("after Heal delivered %d of 2 packets", len(*got))
	}
}

func TestLaw_NoFaultsNoLoss(t *testing.T) {
	l, nw, got := newNet(5, 4, Options{MinLatency: time.Millisecond, MeanLatency: 30 * time.Millisecond})
	count := map[string]int{}
	for i := range 2000 {
		p := []byte(fmt.Sprint(i))
		nw.Send(uint64(1+i%4), uint64(1+(i+1)%4), p)
	}
	for l.Step() {
	}
	for _, d := range *got {
		count[string(d.p)]++
	}
	for i := range 2000 {
		if c := count[fmt.Sprint(i)]; c != 1 {
			t.Fatalf("packet %d delivered %d times", i, c)
		}
	}
	if nw.Sent != 2000 || nw.Delivered != 2000 || nw.Dropped != 0 || nw.Duplicated != 0 {
		t.Fatalf("counters sent=%d delivered=%d dropped=%d dup=%d", nw.Sent, nw.Delivered, nw.Dropped, nw.Duplicated)
	}
	// Loss and duplication happen at roughly the configured rates.
	l2, nw2, got2 := newNet(6, 2, Options{LossProb: 0.2, DupProb: 0.1})
	for range 10000 {
		nw2.Send(1, 2, []byte("x"))
	}
	for l2.Step() {
	}
	if loss := float64(nw2.Dropped) / 10000; loss < 0.17 || loss > 0.23 {
		t.Fatalf("loss rate %.3f, want ~0.2", loss)
	}
	if dup := float64(nw2.Duplicated) / float64(10000-nw2.Dropped); dup < 0.08 || dup > 0.12 {
		t.Fatalf("dup rate %.3f, want ~0.1", dup)
	}
	if uint64(len(*got2)) != nw2.Delivered {
		t.Fatal("Delivered counter disagrees with deliveries")
	}
}
