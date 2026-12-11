package dst

// Race POC AW: the wrapper's optional-method parity (awgen.go).

import (
	"io"
	"io/fs"
	"net"
	"net/netip"
	"testing"
	"time"
)

// awOptional is every optional interface std or the kit asserts on a
// handle of the kind: awgen's dimensions (which the wrapper must answer
// as the inner does) and the rest (which the wrapper never has; the dst
// helpers reach them past it).
var awOptional = map[string]map[string]func(any) bool{
	"conn": {
		"io.ReaderFrom":                   func(v any) bool { _, ok := v.(io.ReaderFrom); return ok },
		"io.WriterTo":                     func(v any) bool { _, ok := v.(io.WriterTo); return ok },
		"io.StringWriter":                 func(v any) bool { _, ok := v.(io.StringWriter); return ok },
		"interface{ CloseWrite() error }": func(v any) bool { _, ok := v.(interface{ CloseWrite() error }); return ok },
		"interface{ CloseRead() error }":  func(v any) bool { _, ok := v.(interface{ CloseRead() error }); return ok },
		"SetLinger":                       func(v any) bool { _, ok := v.(interface{ SetLinger(int) error }); return ok },
		"SetNoDelay":                      func(v any) bool { _, ok := v.(interface{ SetNoDelay(bool) error }); return ok },
		"SetKeepAlive":                    func(v any) bool { _, ok := v.(interface{ SetKeepAlive(bool) error }); return ok },
		"SetKeepAlivePeriod":              func(v any) bool { _, ok := v.(interface{ SetKeepAlivePeriod(time.Duration) error }); return ok },
		"SetReadBuffer":                   func(v any) bool { _, ok := v.(interface{ SetReadBuffer(int) error }); return ok },
		"SetWriteBuffer":                  func(v any) bool { _, ok := v.(interface{ SetWriteBuffer(int) error }); return ok },
	},
	"file": {
		"io.ReaderFrom":   func(v any) bool { _, ok := v.(io.ReaderFrom); return ok },
		"io.WriterTo":     func(v any) bool { _, ok := v.(io.WriterTo); return ok },
		"io.StringWriter": func(v any) bool { _, ok := v.(io.StringWriter); return ok },
		"fs.ReadDirFile":  func(v any) bool { _, ok := v.(fs.ReadDirFile); return ok },
		"Fdatasync":       func(v any) bool { _, ok := v.(interface{ Fdatasync() error }); return ok },
		"Chmod":           func(v any) bool { _, ok := v.(interface{ Chmod(fs.FileMode) error }); return ok },
	},
	"packetConn": {
		"io.StringWriter": func(v any) bool { _, ok := v.(io.StringWriter); return ok },
		"ReadFromUDP": func(v any) bool {
			_, ok := v.(interface {
				ReadFromUDP([]byte) (int, *net.UDPAddr, error)
			})
			return ok
		},
		"WriteToUDPAddrPort": func(v any) bool {
			_, ok := v.(interface {
				WriteToUDPAddrPort([]byte, netip.AddrPort) (int, error)
			})
			return ok
		},
	},
}

// Verifies: the POC's wrapper parity: for every combination of optional
// methods an inner handle can have, the wrapper answers each of awgen's
// assertions as the inner does (both ways: present iff the inner has
// it), lacks every other optional method, forwards each optional call
// to the inner once, and Unwraps to it.
// Fails if: a variant misses one of its mask's methods or has one the
// inner lacks (io.Copy would take another path), or a selector picks the
// wrong variant, or a method forwards nowhere.
func TestAWVariantParity(t *testing.T) {
	type kind struct {
		name  string
		dims  []string
		fakes []any
		wrap  func(any) any
	}
	var kinds []kind
	var cs, fsx, ps []any
	for _, c := range awConnFakes() {
		cs = append(cs, c)
	}
	for _, f := range awFileFakes() {
		fsx = append(fsx, f)
	}
	for _, p := range awPacketConnFakes() {
		ps = append(ps, p)
	}
	kinds = append(kinds,
		kind{"conn", awConnDims, cs, func(v any) any { return newAWConn(nil, v.(net.Conn)) }},
		kind{"file", awFileDims, fsx, func(v any) any { return newAWFile(nil, v.(File)) }},
		kind{"packetConn", awPacketConnDims, ps, func(v any) any { return newAWPacketConn(nil, v.(net.PacketConn)) }},
	)
	for _, k := range kinds {
		if len(k.fakes) != 1<<len(k.dims) {
			t.Fatalf("%s: %d fakes for %d dimensions", k.name, len(k.fakes), len(k.dims))
		}
		for m, in := range k.fakes {
			w := k.wrap(in)
			if got := w.(Unwrapper).Unwrap(); got != in {
				t.Errorf("%s mask %d: Unwrap gives %T, not the inner", k.name, m, got)
			}
			for name, has := range awOptional[k.name] {
				if has(w) != has(in) {
					t.Errorf("%s mask %d (%T over %T): %s: wrapper %v, inner %v", k.name, m, w, in, name, has(w), has(in))
				}
			}
			// Forwarding: each present optional method reaches the inner once.
			var want []string
			if x, ok := w.(io.ReaderFrom); ok {
				x.ReadFrom(nil)
				want = append(want, "ReadFrom")
			}
			if x, ok := w.(io.WriterTo); ok {
				x.WriteTo(nil)
				want = append(want, "WriteTo")
			}
			if x, ok := w.(io.StringWriter); ok {
				x.WriteString("")
				want = append(want, "WriteString")
			}
			if x, ok := w.(interface{ CloseWrite() error }); ok {
				x.CloseWrite()
				want = append(want, "CloseWrite")
			}
			if x, ok := w.(interface{ CloseRead() error }); ok {
				x.CloseRead()
				want = append(want, "CloseRead")
			}
			got := in.(interface{ fakeCalls() []string }).fakeCalls()
			if len(got) != len(want) {
				t.Errorf("%s mask %d: calls reaching the inner %v, want %v", k.name, m, got, want)
				continue
			}
			for i := range got {
				if got[i] != want[i] {
					t.Errorf("%s mask %d: calls reaching the inner %v, want %v", k.name, m, got, want)
					break
				}
			}
		}
	}
	// The negative control: the check sees a difference when there is one.
	if c := awConnFakes()[3]; awOptional["conn"]["io.WriterTo"](&awConn0{awConn{in: c}}) == awOptional["conn"]["io.WriterTo"](c) {
		t.Errorf("the parity check can't tell a variant missing WriterTo")
	}
}
