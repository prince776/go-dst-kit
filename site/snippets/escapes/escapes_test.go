// Package escapes holds the escapes guide's code for libraries that reach
// outside the World.
package escapes

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"errors"
	"io"
	"math/big"
	"net"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
)

// #region cryptorand
// seededRand is crypto/rand.Reader for a test binary: in a simulation it
// draws from the seed, elsewhere it is the real one. The stream is one of
// its own: the crypto packages read a byte more or less at random, which
// must not move the program's other draws.
type seededRand struct{ real io.Reader }

func (r seededRand) Read(p []byte) (int, error) {
	if w := dst.Current(); w != nil && dst.Simulated(w) {
		return w.Rand().Stream("crypto/rand").CryptoRead(p)
	}
	return r.real.Read(p)
}

func init() { rand.Reader = seededRand{rand.Reader} }

// #endregion cryptorand

// #region handshake
// handshake is conn.HandshakeContext(ctx), with the cancellation watched
// by a goroutine of the World.
func handshake(ctx context.Context, conn *tls.Conn) error {
	stop := dst.AfterDone(ctx, func() { conn.NetConn().Close() })
	defer stop()
	err := conn.HandshakeContext(context.WithoutCancel(ctx))
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

// #endregion handshake

// Signing beside the program's own draws replays: the byte crypto/ecdsa
// reads or not at random doesn't move them.
func TestSigningMovesNoOtherDraw(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	dsttest.Run(t, dsttest.Options{Seeds: 30, DeterminismChecks: 30}, func(h *dsttest.Harness) {
		h.Go(func(w *dst.World) {
			for range 10 {
				ecdsa.SignASN1(rand.Reader, key, make([]byte, 32))
				w.Sleep(time.Duration(w.Rand().IntN(1000)) * time.Millisecond)
			}
		})
	})
}

// A library that draws its timeouts from crypto/rand.Reader, as etcd's
// raft does, replays.
func TestLibraryRandomnessReplays(t *testing.T) {
	dsttest.Run(t, dsttest.Options{Seeds: 30, DeterminismChecks: 30}, func(h *dsttest.Harness) {
		h.Go(func(w *dst.World) {
			for range 20 {
				n, _ := rand.Int(rand.Reader, big.NewInt(50))
				w.Sleep(time.Duration(n.Int64()) * time.Millisecond)
			}
		})
	})
}

// A handshake with a server that never answers ends at the context's
// deadline, with no goroutine outside the World.
func TestHandshakeCancelled(t *testing.T) {
	dsttest.Run(t, dsttest.Options{Seeds: 30}, func(h *dsttest.Harness) {
		h.Host("mute", func(w *dst.World) {
			ln, err := w.Net().Listen("tcp", ":443")
			var open []net.Conn
			for err == nil {
				var c net.Conn
				if c, err = ln.Accept(); err == nil {
					open = append(open, c)
				}
			}
		})
		cancelled := h.Sometimes("cancelled mid-handshake")
		h.Go(func(w *dst.World) {
			w.Sleep(time.Millisecond)
			c, err := w.Net().Dial("tcp", "mute:443")
			if err != nil {
				return
			}
			defer c.Close()
			ctx, cancel := dst.WithTimeout(w, context.Background(), 100*time.Millisecond)
			defer cancel()
			err = handshake(ctx, tls.Client(c, &tls.Config{ServerName: "mute", Time: w.Now}))
			if !errors.Is(err, context.DeadlineExceeded) {
				h.Failf("handshake: %v", err)
			}
			cancelled()
		})
	})
}
