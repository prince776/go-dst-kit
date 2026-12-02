package devices

import (
	"testing"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/device/devicetest"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/sim"
)

func TestWrapped(t *testing.T) {
	start := func(w *dst.World) {}
	dsttest.Run(t, dsttest.Options{Seeds: 1}, func(h *dsttest.Harness) {
		// #region wrap
		h.Host("db", start, dsttest.RootDisk(func(env sim.Env) device.Disk {
			return withQuota(dsttest.DefaultDisk(env), 10<<30)
		}))
		// #endregion wrap
	})
}

// #region contract
func TestMyDisk(t *testing.T) {
	devicetest.FS(t, func(env sim.Env) device.Disk { return withQuota(dsttest.DefaultDisk(env), 10<<30) })
}

// #endregion contract
