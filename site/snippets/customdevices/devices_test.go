package customdevices

import (
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/realworld"
	"github.com/prince776/go-dst-kit/sim"
	"github.com/prince776/go-dst-kit/site/snippets/customdevices/hsm"
)

// Fake is the test's HSM.
type Fake struct {
	env  sim.Env
	busy bool
}

func NewFake(env sim.Env) *Fake                              { return &Fake{env: env} }
func (f *Fake) Open() (int, error)                           { return 1, nil }
func (f *Fake) Sign(session int, msg string) (string, error) { return msg, nil }

type logged struct {
	device.Disk
	env sim.Env
}

func (l logged) Unwrap() any { return l.Disk }

func host(h *dsttest.Harness, start func(w *dst.World)) *dsttest.Host {
	// #region host
	db1 := h.Host("db1", start,
		dsttest.Device("hsm-a", func(env sim.Env) *Fake { return NewFake(env) }),
		dsttest.Mount("wal", dsttest.Disk(func(env sim.Env) device.Disk { return logged{dsttest.DefaultDisk(env), env} }), dsttest.Named("wal")))
	// #endregion host
	return db1
}

func production(hsmClient hsm.Module) *dst.World {
	// #region production
	w := realworld.New(realworld.Options{Devices: realworld.Named{"hsm-a": hsmClient}})
	// #endregion production
	return w
}

func lookup(w *dst.World) {
	// #region lookup
	m := dst.Device[hsm.Module](w, "hsm-a")           // panics, naming it, if missing or not a Module
	m, ok := dst.LookupDevice[hsm.Module](w, "hsm-a") // or: ok false
	all := dst.Devices[hsm.Module](w)                 // every device that is a Module, in name order
	// #endregion lookup
	_, _, _ = m, ok, all
}

var Fail = fault.Scheduled("hsm.fail", fault.Every(500*time.Millisecond, 2*time.Second),
	fault.Devices[*Fake](""),
	// #region overlap
	func(d fault.Device, inj *fault.Injection) fault.Undo {
		f, _ := fault.As[*Fake](d.Value())
		if f.busy {
			return fault.Undo{} // already failing: this one does nothing
		}
		f.busy = true
		return inj.For(func() { f.busy = false })
	},
	// #endregion overlap
	fault.Lasting(10*time.Millisecond, 500*time.Millisecond))

func options() dsttest.Options {
	return dsttest.Options{
		// #region enable
		Faults: fault.Enable("process.terminate", "host.power-loss", "link.cut").With(Fail),
		// #endregion enable
	}
}

func TestCompiles(t *testing.T) { _, _, _, _ = host, production, lookup, options }
