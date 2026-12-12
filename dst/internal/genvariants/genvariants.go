// Package genvariants writes the tracking layer's wrapper variants.
//
// A variant wraps one kind of handle -- a file, a conn, a listener, a
// packet conn -- and exposes exactly the inner value's membership in
// the kind's fixed list of optional interfaces: the ones the standard
// library and common libraries assert on (io.Copy's ReaderFrom and
// WriterTo, io.WriteString's StringWriter, net/http's closeWriter,
// ...). Kit-only optional methods stay behind dst.As: every variant
// carries an Unwrap, and the generated parity test pins the boundary
// from both sides.
//
// Every method a variant exposes -- the base interface's and each
// optional one's -- is an explicit forwarding method on the variant
// (GO-B point 2): use-after-close (step 4) hooks each call in one
// place per kind, and nothing is promoted from an embedded interface
// field.
//
// The tables below are the single source: from them the generator
// writes both the production file (dst/trackvar.go: the variants and
// the selectors) and the test file (dst/trackvar_test.go: one fake
// inner per membership combination, the parity and forwarding tests
// over all of them, and the staleness check). Change a table, then run
//
//	go generate ./dst
//
// from the repository root.
package genvariants

import (
	"go/format"
	"strings"
)

// method is one method of a kind, written out by hand once: the
// declaration's parameter and result lists, the argument list the
// forwarding call passes, and the fake inner's counting body.
type method struct {
	name    string
	params  string
	call    string
	results string
	fake    string
}

// sig renders the method's parameter list, "()" when it takes none.
func (m method) sig() string {
	if m.params == "" {
		return "()"
	}
	return m.params
}

// decl renders the method as a generated one-line forward: recv is the
// variant's receiver ("v *trackConnV3"), inner the field the call goes
// to ("v.inner").
func (m method) decl(recv, inner string) string {
	hook := "\tv.tc.use(\"" + m.name + "\")\n"
	if quietAfterClose[m.name] {
		hook = ""
	}
	return "func (" + recv + ") " + m.name + m.sig() + m.results +
		" {\n" + hook + "\treturn " + inner + "." + m.name + "(" + m.call + ")\n}\n"
}

// quietAfterClose are the accessors that work on a closed handle in the
// standard library (os.File.Name, net.Conn's addresses, a listener's
// Addr): the use-after-close hook leaves them out.
var quietAfterClose = map[string]bool{"Name": true, "LocalAddr": true, "RemoteAddr": true, "Addr": true}

// fakeDecl renders the method on a fake type (receiver "f"), counting
// the call. fake is the body, one line or several; gofmt fixes the
// indentation of the multiline ones.
func (m method) fakeDecl(recv string) string {
	body := m.fake
	if strings.Contains(body, "\n") {
		var b strings.Builder
		b.WriteString("func (" + recv + ") " + m.name + m.sig() + m.results + " {\n")
		for line := range strings.SplitSeq(body, "\n") {
			b.WriteString("\t" + line + "\n")
		}
		b.WriteString("}\n")
		return b.String()
	}
	return "func (" + recv + ") " + m.name + m.sig() + m.results + " { " + body + " }\n"
}

// wrapComment wraps text into lines of at most width characters, for
// use after a "// " comment prefix.
func wrapComment(text string, width int) []string {
	var lines []string
	cur := ""
	for _, w := range strings.Fields(text) {
		switch {
		case cur == "":
			cur = w
		case len(cur)+1+len(w) <= width:
			cur += " " + w
		default:
			lines = append(lines, cur)
			cur = w
		}
	}
	if cur != "" {
		lines = append(lines, cur)
	}
	return lines
}

// optionalSpec is one optional interface of a kind (bucket (i)): the
// selector asserts the inner against iface, stores it in the variant's
// field, and the variants expose its methods by forwarding.
type optionalSpec struct {
	name    string // display name, e.g. "io.ReaderFrom"
	iface   string // the asserted type: "io.ReaderFrom", "closeWriter", ...
	field   string // the variant field and selector variable holding the inner as this interface
	methods []method
}

// boundarySpec is a kit-only optional method (bucket (ii)): reached
// through dst.As and Unwrap, never a variant method. The generated
// parity test asserts no variant grows one while its inner lacks it.
type boundarySpec struct {
	name  string
	iface string
}

// kindSpec is one handle kind: the base interface, the (i) optional
// interfaces in mask-bit order, the (ii) boundary, and the generated
// test's fake pieces.
type kindSpec struct {
	prefix      string // variant prefix, e.g. "trackConn"
	fakePrefix  string // fake prefix, e.g. "fakeConn"
	fakeBase    string // fake base type name, e.g. "fakeConnBase"
	base        string // the base interface, e.g. "net.Conn"
	innerDoc    string // how the variant docs name the inner, e.g. "a connection"
	ctor        string // selector name, e.g. "newTrackedConn"
	ctorDoc     []string
	ctorParams  []string // e.g. "th trackHandle", "name string", "c net.Conn"
	innerArg    string   // the selector's inner-value parameter, e.g. "c"
	ret         string   // the selector's result type
	kindConst   string   // the resourcetrack kind, e.g. "resourcetrack.KindConn"
	baseMethods []method
	intercept   map[string]string // method -> generated body (Close; listener Accept)
	// stateFields are variant struct fields beyond inner and tc (the
	// listener's recorded address and accept counter); ctorState are
	// the constructor's assignments to them.
	stateFields []string
	ctorState   []string
	optional    []optionalSpec
	boundary    []boundarySpec
	fakeFields  []string // extra fake-base field declarations (the listener's queue)
	fakeDoc     []string
	countsDoc   []string
	testDoc     []string
}

var connKind = kindSpec{
	prefix:     "trackConn",
	fakePrefix: "fakeConn",
	fakeBase:   "fakeConnBase",
	base:       "net.Conn",
	innerDoc:   "a connection",
	ctor:       "newTrackedConn",
	ctorDoc: []string{
		"// newTrackedConn wraps a connection, registering it under name and",
		"// exposing exactly the optional interfaces its inner has: the variant",
		"// for the inner's membership combination forwards every call to the",
		"// inner, Close unregisters first. The assertions below are the only",
		"// thing this may do besides forwarding (no device call, no",
		"// allocation beyond what the inner does).",
	},
	ctorParams: []string{"th trackHandle", "name string", "c net.Conn"},
	innerArg:   "c",
	ret:        "net.Conn",
	kindConst:  "resourcetrack.KindConn",
	baseMethods: []method{
		{name: "Read", params: "(p []byte)", call: "p", results: " (int, error)", fake: "f.nRead++; return 0, nil"},
		{name: "Write", params: "(p []byte)", call: "p", results: " (int, error)", fake: "f.nWrite++; return len(p), nil"},
		{name: "SetDeadline", params: "(t time.Time)", call: "t", results: " error", fake: "f.nSetDeadline++; return nil"},
		{name: "SetReadDeadline", params: "(t time.Time)", call: "t", results: " error", fake: "f.nSetReadDeadline++; return nil"},
		{name: "SetWriteDeadline", params: "(t time.Time)", call: "t", results: " error", fake: "f.nSetWriteDeadline++; return nil"},
		{name: "LocalAddr", params: "", call: "", results: " net.Addr", fake: "f.nLocalAddr++; return &net.TCPAddr{}"},
		{name: "RemoteAddr", params: "", call: "", results: " net.Addr", fake: "f.nRemoteAddr++; return &net.TCPAddr{}"},
		{name: "Close", params: "", call: "", results: " error", fake: "f.nClose++; f.closed = true; return nil"},
	},
	intercept: map[string]string{
		"Close": "\tv.tc.close()\n\treturn v.inner.Close()",
	},
	optional: []optionalSpec{
		{
			name: "io.ReaderFrom", iface: "io.ReaderFrom", field: "rf",
			methods: []method{{name: "ReadFrom", params: "(r io.Reader)", call: "r", results: " (int64, error)", fake: "f.nReadFrom++; return 0, nil"}},
		},
		{
			name: "io.WriterTo", iface: "io.WriterTo", field: "wt",
			methods: []method{{name: "WriteTo", params: "(w io.Writer)", call: "w", results: " (int64, error)", fake: "f.nWriteTo++; return 0, nil"}},
		},
		{
			name: "io.StringWriter", iface: "io.StringWriter", field: "sw",
			methods: []method{{name: "WriteString", params: "(s string)", call: "s", results: " (int, error)", fake: "f.nWriteString++; return 0, nil"}},
		},
		{
			name: "closeWriter", iface: "closeWriter", field: "cw",
			methods: []method{{name: "CloseWrite", params: "", call: "", results: " error", fake: "f.nCloseWrite++; return nil"}},
		},
		{
			name: "closeReader", iface: "closeReader", field: "cr",
			methods: []method{{name: "CloseRead", params: "", call: "", results: " error", fake: "f.nCloseRead++; return nil"}},
		},
	},
	boundary: []boundarySpec{
		{name: "SetLinger", iface: "interface{ SetLinger(int) error }"},
		{name: "SetNoDelay", iface: "interface{ SetNoDelay(bool) error }"},
		{name: "SetKeepAlive", iface: "interface{ SetKeepAlive(bool) error }"},
		{name: "SetKeepAlivePeriod", iface: "interface{ SetKeepAlivePeriod(time.Duration) error }"},
		{name: "SetKeepAliveConfig", iface: "interface{ SetKeepAliveConfig(net.KeepAliveConfig) error }"},
		{name: "SetReadBuffer", iface: "interface{ SetReadBuffer(int) error }"},
		{name: "SetWriteBuffer", iface: "interface{ SetWriteBuffer(int) error }"},
	},
	fakeDoc: []string{
		"// fakeConnBase is the conn fake's recording base: every method",
		"// counts its call. The per-mask fakes embed it and add exactly the",
		"// mask's optional methods, so a fake and the variant it wraps come",
		"// from one table and can't drift apart.",
	},
	countsDoc: []string{
		"// counts is how the tests reach the recording base through a fake's",
		"// concrete type (the per-mask fakes embed it).",
	},
	testDoc: []string{
		"// Verifies: [leak-no-schedule-change]",
		"// For every membership combination over a kind's optional interface",
		"// list -- one fake inner per combination, wrapped through the real",
		"// selector -- the wrapper implements each listed interface if and",
		"// only if the inner does: io.Copy, bufio, io.WriteString and",
		"// net/http's closeWriter take the same path over a tracked handle as",
		"// over the handle itself, for any device, a user's included.",
		"// Fails if: a wrapper has an interface its inner lacks or lacks one",
		"// its inner has (a copy takes another path, a raw CloseWrite fails);",
		"// a call reaches the inner zero or twice; or Close doesn't",
		"// unregister. TestTrackVarParityCanFail shows the check can fail.",
	},
}

var fileKind = kindSpec{
	prefix:     "trackFile",
	fakePrefix: "fakeFile",
	fakeBase:   "fakeFileBase",
	base:       "File",
	innerDoc:   "an opened file",
	ctor:       "newTrackedFile",
	ctorDoc: []string{
		"// newTrackedFile wraps an opened file, registering it under name and",
		"// exposing exactly the optional interfaces its inner has (see",
		"// newTrackedConn). fs.ReadDirFile needs no variant: the base ReadDir",
		"// is exactly its method, so every File -- wrapper included --",
		"// satisfies it.",
	},
	ctorParams: []string{"th trackHandle", "name string", "f File"},
	innerArg:   "f",
	ret:        "File",
	kindConst:  "resourcetrack.KindFile",
	baseMethods: []method{
		{name: "Read", params: "(p []byte)", call: "p", results: " (int, error)", fake: "f.nRead++; return 0, nil"},
		{name: "Write", params: "(p []byte)", call: "p", results: " (int, error)", fake: "f.nWrite++; return len(p), nil"},
		{name: "ReadAt", params: "(p []byte, off int64)", call: "p, off", results: " (int, error)", fake: "f.nReadAt++; return 0, nil"},
		{name: "WriteAt", params: "(p []byte, off int64)", call: "p, off", results: " (int, error)", fake: "f.nWriteAt++; return len(p), nil"},
		{name: "Seek", params: "(offset int64, whence int)", call: "offset, whence", results: " (int64, error)", fake: "f.nSeek++; return 0, nil"},
		{name: "Close", params: "", call: "", results: " error", fake: "f.nClose++; f.closed = true; return nil"},
		{name: "Name", params: "", call: "", results: " string", fake: `f.nName++; return "fake"`},
		{name: "Stat", params: "", call: "", results: " (fs.FileInfo, error)", fake: "f.nStat++; return nil, nil"},
		{name: "Sync", params: "", call: "", results: " error", fake: "f.nSync++; return nil"},
		{name: "Truncate", params: "(size int64)", call: "size", results: " error", fake: "f.nTruncate++; return nil"},
		{name: "ReadDir", params: "(n int)", call: "n", results: " ([]fs.DirEntry, error)", fake: "f.nReadDir++; return nil, nil"},
	},
	intercept: map[string]string{
		"Close": "\tv.tc.close()\n\treturn v.inner.Close()",
	},
	optional: []optionalSpec{
		{
			name: "io.ReaderFrom", iface: "io.ReaderFrom", field: "rf",
			methods: []method{{name: "ReadFrom", params: "(r io.Reader)", call: "r", results: " (int64, error)", fake: "f.nReadFrom++; return 0, nil"}},
		},
		{
			name: "io.WriterTo", iface: "io.WriterTo", field: "wt",
			methods: []method{{name: "WriteTo", params: "(w io.Writer)", call: "w", results: " (int64, error)", fake: "f.nWriteTo++; return 0, nil"}},
		},
		{
			name: "io.StringWriter", iface: "io.StringWriter", field: "sw",
			methods: []method{{name: "WriteString", params: "(s string)", call: "s", results: " (int, error)", fake: "f.nWriteString++; return 0, nil"}},
		},
	},
	boundary: []boundarySpec{
		{name: "Fdatasync", iface: "interface{ Fdatasync() error }"},
		{name: "Preallocate", iface: "interface{ Preallocate(off, n int64) error }"},
		{name: "MmapRead", iface: "interface{ MmapRead() ([]byte, func() error, error) }"},
		{name: "Chmod", iface: "interface{ Chmod(fs.FileMode) error }"},
		{name: "Readdirnames", iface: "interface{ Readdirnames(int) ([]string, error) }"},
		{name: "Readdir", iface: "interface{ Readdir(int) ([]fs.FileInfo, error) }"},
	},
	fakeDoc: []string{
		"// fakeFileBase is the file fake's recording base (see",
		"// fakeConnBase). Name returns \"fake\" so a forwarding test can tell",
		"// the value came through.",
	},
	countsDoc: connKind.countsDoc,
	testDoc:   connKind.testDoc,
}

var packetConnKind = kindSpec{
	prefix:     "trackPacketConn",
	fakePrefix: "fakePC",
	fakeBase:   "fakePCBase",
	base:       "net.PacketConn",
	innerDoc:   "a packet connection",
	ctor:       "newTrackedPacketConn",
	ctorDoc: []string{
		"// newTrackedPacketConn wraps a packet connection, registering it",
		"// under address and exposing exactly the optional interfaces its",
		"// inner has (see newTrackedConn). io.ReaderFrom and io.WriterTo are",
		"// no dimensions and need not be: their signatures collide with",
		"// PacketConn's own ReadFrom and WriteTo, so no PacketConn -- wrapper",
		"// or inner -- can ever satisfy them, and membership parity holds",
		"// automatically in both directions.",
	},
	ctorParams: []string{"th trackHandle", "address string", "pc net.PacketConn"},
	innerArg:   "pc",
	ret:        "net.PacketConn",
	kindConst:  "resourcetrack.KindPacketConn",
	// net.PacketConn is ReadFrom, WriteTo, LocalAddr, the three
	// deadlines and Close -- not ReadPacket/WritePacket, which no kit
	// helper reaches and no built-in device has (scan, 2026-12-12).
	baseMethods: []method{
		{name: "ReadFrom", params: "(p []byte)", call: "p", results: " (int, net.Addr, error)", fake: "f.nReadFrom++; return 0, nil, nil"},
		{name: "WriteTo", params: "(p []byte, addr net.Addr)", call: "p, addr", results: " (int, error)", fake: "f.nWriteTo++; return len(p), nil"},
		{name: "LocalAddr", params: "", call: "", results: " net.Addr", fake: "f.nLocalAddr++; return &net.UDPAddr{}"},
		{name: "SetDeadline", params: "(t time.Time)", call: "t", results: " error", fake: "f.nSetDeadline++; return nil"},
		{name: "SetReadDeadline", params: "(t time.Time)", call: "t", results: " error", fake: "f.nSetReadDeadline++; return nil"},
		{name: "SetWriteDeadline", params: "(t time.Time)", call: "t", results: " error", fake: "f.nSetWriteDeadline++; return nil"},
		{name: "Close", params: "", call: "", results: " error", fake: "f.nClose++; f.closed = true; return nil"},
	},
	intercept: map[string]string{
		"Close": "\tv.tc.close()\n\treturn v.inner.Close()",
	},
	optional: []optionalSpec{
		{
			name: "io.StringWriter", iface: "io.StringWriter", field: "sw",
			methods: []method{{name: "WriteString", params: "(s string)", call: "s", results: " (int, error)", fake: "f.nWriteString++; return 0, nil"}},
		},
	},
	boundary: []boundarySpec{
		{name: "ReadFromUDP", iface: "interface{ ReadFromUDP([]byte) (int, *net.UDPAddr, error) }"},
		{name: "WriteToUDP", iface: "interface{ WriteToUDP([]byte, *net.UDPAddr) (int, error) }"},
		{name: "ReadFromUDPAddrPort", iface: "interface{ ReadFromUDPAddrPort([]byte) (int, netip.AddrPort, error) }"},
		{name: "WriteToUDPAddrPort", iface: "interface{ WriteToUDPAddrPort([]byte, netip.AddrPort) (int, error) }"},
		{name: "SetReadBuffer", iface: "interface{ SetReadBuffer(int) error }"},
		{name: "SetWriteBuffer", iface: "interface{ SetWriteBuffer(int) error }"},
	},
	fakeDoc: []string{
		"// fakePCBase is the packet-conn fake's recording base (see",
		"// fakeConnBase).",
	},
	countsDoc: connKind.countsDoc,
	testDoc:   connKind.testDoc,
}

var listenerKind = kindSpec{
	prefix:     "trackListener",
	fakePrefix: "fakeListener",
	fakeBase:   "fakeListener",
	base:       "net.Listener",
	innerDoc:   "a listening socket",
	ctor:       "newTrackedListener",
	ctorDoc: []string{
		"// newTrackedListener wraps a listening socket, registering it under",
		"// address. Accept registers each connection it takes under the",
		"// listener's address and the accept's ordinal -- tracking names",
		"// handles from the user's arguments only, so it never asks an",
		"// accepted conn where its peer is -- and forwards everything",
		"// else verbatim.",
	},
	ctorParams: []string{"th trackHandle", "address string", "ln net.Listener"},
	innerArg:   "ln",
	ret:        "net.Listener",
	kindConst:  "resourcetrack.KindListener",
	baseMethods: []method{
		{
			name: "Accept", params: "", call: "", results: " (net.Conn, error)",
			fake: "f.nAccept++\nif len(f.queued) == 0 {\nreturn nil, errors.New(\"fakeListener: no queued conn\")\n}\nc := f.queued[0]\nf.queued = f.queued[1:]\nreturn c, nil",
		},
		{name: "Close", params: "", call: "", results: " error", fake: "f.nClose++; f.closed = true; return nil"},
		{name: "Addr", params: "", call: "", results: " net.Addr", fake: "f.nAddr++; return &net.TCPAddr{}"},
	},
	intercept: map[string]string{
		"Close": "\tv.tc.close()\n\treturn v.inner.Close()",
		"Accept": `	v.tc.use("Accept")
	c, err := v.inner.Accept()
	if err != nil {
		return nil, err
	}
	// The entry's name comes from the user's arguments only (the
	// listener's recorded address and the accept's ordinal): asking
	// the conn's RemoteAddr would be a device call the user never
	// made. The mutex is never held across a forwarded call.
	v.tc.mu.Lock()
	v.accepts++
	ordinal := v.accepts
	v.tc.mu.Unlock()
	return newTrackedConn(v.tc.th, acceptName(v.addr, ordinal), c), nil`,
	},
	boundary: []boundarySpec{
		{name: "SetDeadline", iface: "interface{ SetDeadline(time.Time) error }"},
	},
	stateFields: []string{
		"addr    string // the listener's recorded address, for Accept's names",
		"accepts int    // conns accepted so far, guarded by tc.mu",
	},
	ctorState:  []string{"addr: address"},
	fakeFields: []string{"queued []net.Conn"},
	fakeDoc: []string{
		"// fakeListener is the listener fake: Accept pops the queue (the",
		"// test queues fakes for it to hand out), everything else counts.",
	},
	countsDoc: connKind.countsDoc,
	testDoc:   connKind.testDoc,
}

// kinds is the generator's single source, in emission order.
var kinds = []kindSpec{connKind, fileKind, packetConnKind, listenerKind}

// Files renders both generated files, gofmt-formatted, keyed by file
// name: "trackvar.go" (the variants and selectors) and
// "trackvar_test.go" (the fakes, the parity and forwarding tests, the
// staleness check). The staleness test compares these against the
// checked-in files byte for byte.
func Files() map[string][]byte {
	out := map[string][]byte{
		"trackvar.go":      formatOrPanic("trackvar.go", renderProd()),
		"trackvar_test.go": formatOrPanic("trackvar_test.go", renderTest()),
	}
	return out
}

func formatOrPanic(name, src string) []byte {
	b, err := format.Source([]byte(src))
	if err != nil {
		panic("genvariants: " + name + ": " + err.Error())
	}
	return b
}

func renderProd() string {
	var b strings.Builder
	b.WriteString("// Code generated by ./internal/genvariants; DO NOT EDIT.\n")
	b.WriteString("//\n")
	b.WriteString("// The tracking layer's wrapper variants: one type per\n")
	b.WriteString("// membership combination over each kind's optional-interface\n")
	b.WriteString("// list (httpsnoop-style), every method an explicit forward to\n")
	b.WriteString("// the stored inner, Close the one interception. Regenerate\n")
	b.WriteString("// with go generate ./dst after changing a table.\n\n")
	b.WriteString("package dst\n\nimport (\n")
	b.WriteString("\t\"io\"\n\t\"io/fs\"\n\t\"net\"\n\t\"time\"\n\n")
	b.WriteString("\t\"github.com/prince776/go-dst-kit/internal/resourcetrack\"\n)\n\n")
	b.WriteString("// closeWriter and closeReader are conns' half-close\n")
	b.WriteString("// interfaces in the variant table: net/http's server asserts\n")
	b.WriteString("// CloseWrite on its connection (server.go's closeWriter), and\n")
	b.WriteString("// the kit's CloseRead helper reaches CloseRead (net.go). Both\n")
	b.WriteString("// are named here so the generated fakes and the variants\n")
	b.WriteString("// assert one declaration each.\n")
	b.WriteString("type closeWriter interface{ CloseWrite() error }\n\n")
	b.WriteString("type closeReader interface{ CloseRead() error }\n\n")
	for i := range kinds {
		k := &kinds[i]
		b.WriteString(renderKind(k))
		b.WriteString("\n")
	}
	return b.String()
}

func renderKind(k *kindSpec) string {
	var b strings.Builder
	n := 1 << len(k.optional)
	for mask := range n {
		b.WriteString(renderVariant(k, mask))
	}
	// Compile-time assertions: every variant is its base and an
	// Unwrapper, and each mask bit's interface is implemented.
	b.WriteString("var (\n")
	for mask := range n {
		vt := k.variant(mask)
		b.WriteString("\t_ " + k.base + " = (*" + vt + ")(nil)\n")
		b.WriteString("\t_ Unwrapper = (*" + vt + ")(nil)\n")
		for bit, opt := range k.optional {
			if mask&(1<<bit) != 0 {
				b.WriteString("\t_ " + opt.iface + " = (*" + vt + ")(nil)\n")
			}
		}
	}
	b.WriteString(")\n\n")
	b.WriteString(renderSelector(k))
	return b.String()
}

func (k *kindSpec) variant(mask int) string {
	return k.prefix + "V" + itoa(mask)
}

func (k *kindSpec) fake(mask int) string {
	return k.fakePrefix + "M" + itoa(mask)
}

func renderVariant(k *kindSpec, mask int) string {
	vt := k.variant(mask)
	var b strings.Builder
	// Doc.
	text := vt + " wraps " + k.innerDoc
	var have []string
	for bit, opt := range k.optional {
		if mask&(1<<bit) != 0 {
			have = append(have, opt.name)
		}
	}
	if len(have) == 0 {
		text += " with no optional interfaces: every method forwards to the inner and Close unregisters first."
	} else {
		text += " whose inner also implements " + strings.Join(have, ", ")
		text += "; every method forwards to the inner and Close unregisters first."
	}
	for _, line := range wrapComment(text, 78) {
		b.WriteString("// " + line + "\n")
	}
	// Struct.
	b.WriteString("type " + vt + " struct {\n")
	b.WriteString("\tinner " + k.base + "\n")
	b.WriteString("\ttc    trackClose\n")
	for _, f := range k.stateFields {
		b.WriteString("\t" + f + "\n")
	}
	for bit, opt := range k.optional {
		if mask&(1<<bit) != 0 {
			b.WriteString("\t" + pad(opt.field, 6) + opt.iface + "\n")
		}
	}
	b.WriteString("}\n\n")
	// Base methods, explicit forwards (Close intercepted).
	for _, m := range k.baseMethods {
		if body, ok := k.intercept[m.name]; ok {
			b.WriteString("func (v *" + vt + ") " + m.name + m.sig() + m.results + " {\n")
			b.WriteString(body + "\n")
			b.WriteString("}\n\n")
			continue
		}
		b.WriteString(m.decl("v *"+vt, "v.inner") + "\n")
	}
	// Optional methods, explicit forwards on the stored inner.
	for bit, opt := range k.optional {
		if mask&(1<<bit) == 0 {
			continue
		}
		for _, m := range opt.methods {
			b.WriteString(m.decl("v *"+vt, "v."+opt.field) + "\n")
		}
	}
	// Unwrap: the kit's As walks it to the inner's kit-only methods.
	b.WriteString("\n// Unwrap is the wrapped handle: dst.As walks it to the\n")
	b.WriteString("// inner's kit-only optional methods.\n")
	b.WriteString("func (v *" + vt + ") Unwrap() any { return v.inner }\n\n")
	return b.String()
}

func renderSelector(k *kindSpec) string {
	var b strings.Builder
	for _, line := range k.ctorDoc {
		b.WriteString(line + "\n")
	}
	params := strings.Join(k.ctorParams, ", ")
	b.WriteString("func " + k.ctor + "(" + params + ") " + k.ret + " {\n")
	n := 1 << len(k.optional)
	if len(k.optional) > 0 {
		for _, opt := range k.optional {
			b.WriteString("\t" + opt.field + ", has" + upper(opt.field) + " := " + k.innerArg + ".(" + opt.iface + ")\n")
		}
		b.WriteString("\tmask := 0\n")
		for bit, opt := range k.optional {
			b.WriteString("\tif has" + upper(opt.field) + " {\n\t\tmask |= " + itoa(1<<bit) + "\n\t}\n")
		}
	}
	if n == 1 {
		// The single-variant kind: no mask, no switch.
		b.WriteString(renderCtorBody(k, 0))
		b.WriteString("}\n")
		return b.String()
	}
	b.WriteString("\tswitch mask {\n")
	for mask := range n {
		b.WriteString("\tcase " + itoa(mask) + ":\n")
		b.WriteString(renderCtorBody(k, mask))
	}
	b.WriteString("\t}\n")
	b.WriteString("\tpanic(\"genvariants: unreachable mask\")\n")
	b.WriteString("}\n")
	return b.String()
}

// renderCtorBody renders one constructor case's body (the case line is
// the caller's, shared with the single-variant path).
func renderCtorBody(k *kindSpec, mask int) string {
	vt := k.variant(mask)
	var b strings.Builder
	fields := "inner: " + k.innerArg + ", tc: trackClose{th: th}"
	for _, s := range k.ctorState {
		fields += ", " + s
	}
	for bit, opt := range k.optional {
		if mask&(1<<bit) != 0 {
			fields += ", " + opt.field + ": " + opt.field
		}
	}
	b.WriteString("\t\tv := &" + vt + "{" + fields + "}\n")
	b.WriteString("\t\tv.tc.entry = newTracked(th, " + k.kindConst + ", " + nameArg(k) + ", v)\n")
	b.WriteString("\t\treturn v\n")
	return b.String()
}

// nameArg is the selector's name parameter: every kind passes the
// address or path the handle was opened under.
func nameArg(k *kindSpec) string {
	for _, p := range k.ctorParams {
		if strings.HasPrefix(p, "name ") || strings.HasPrefix(p, "address ") {
			return strings.Fields(p)[0]
		}
	}
	panic("genvariants: " + k.ctor + " has no name/address parameter")
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var digits []byte
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	return string(digits)
}

func upper(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// pad pads s with spaces to at least width w plus one (for struct
// field alignment before gofmt; gofmt does the real aligning).
func pad(s string, w int) string {
	s += " "
	for len(s) < w {
		s += " "
	}
	return s
}
