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
// The same layer is race detection's World-layer boundary (dst's
// trackrace.go): every method has a race path, taken when the wrapper's
// trackHandle says so (race(), a constant nil without -race), that runs
// the inner's call inside devmark.Call and records what a syscall would
// on the caller. A method's race path is written in its table entry
// (method.race) or, for a call with no buffer and no edge, derived from
// its arity (devmark.RetN / RetNxM over the method value).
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
// forwarding call passes, and the fake inner's counting body. hook
// replaces the use-after-close hook (Close's unregistering); race is
// the race path's body ($S the run's scheduler, $I the inner), "" for
// the one derived from the arity (raceBody).
type method struct {
	name    string
	params  string
	call    string
	results string
	fake    string
	hook    string
	race    string
	// link is the link layer's hook (dst/links.go): the method is
	// generated as an outer method that runs the hook around the one
	// forwarded call when the handle keeps links, and the unchanged
	// forward, under the name <name>0, otherwise. The method set is the
	// same either way.
	link *linkSpec
}

// linkSpec is a method's link hook: the field of trackClose holding the
// handle's link state (lk in the body), the statements before the call
// (pre; "tok := lk.begin()" makes the token) and after it (post), where
// $R is the call's results, r0, r1, ....
type linkSpec struct {
	field string
	pre   string
	post  string
}

// lk makes a linkSpec.
func lk(field, pre, post string) *linkSpec { return &linkSpec{field, pre, post} }

// zeroName is the name the unhooked forward goes by.
func (m method) zeroName() string {
	return strings.ToLower(m.name[:1]) + m.name[1:] + "0"
}

// declLinked renders a hooked method: the outer method and the forward.
func (m method) declLinked(recv, inner, hook string) string {
	n := resultCount(m.results)
	var rs []string
	for i := range n {
		rs = append(rs, "r"+itoa(i))
	}
	res := strings.Join(rs, ", ")
	var b strings.Builder
	b.WriteString("func (" + recv + ") " + m.name + m.sig() + m.results + " {\n" + hook)
	b.WriteString("\tif lk := v.tc." + m.link.field + "; lk != nil {\n")
	if m.link.pre != "" {
		b.WriteString("\t\t" + m.link.pre + "\n")
	}
	b.WriteString("\t\t" + res + " := v." + m.zeroName() + "(" + m.call + ")\n")
	if m.link.post != "" {
		b.WriteString("\t\t" + strings.ReplaceAll(m.link.post, "$R", res) + "\n")
	}
	b.WriteString("\t\treturn " + res + "\n\t}\n")
	// The unhooked path is the method's own body, unchanged: a device
	// sees the frames it always saw without links. The hooked path runs
	// a copy of it (zeroName).
	body := raceBranch(m.raceBody(inner)) + "\treturn " + inner + "." + m.name + "(" + m.call + ")\n}\n\n"
	b.WriteString(body)
	b.WriteString("func (" + recv + ") " + m.zeroName() + m.sig() + m.results + " {\n" + body)
	return b.String()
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
	if m.hook != "" {
		hook = "\t" + m.hook + "\n"
	}
	if m.link != nil {
		return m.declLinked(recv, inner, hook)
	}
	return "func (" + recv + ") " + m.name + m.sig() + m.results +
		" {\n" + hook + raceBranch(m.raceBody(inner)) + "\treturn " + inner + "." + m.name + "(" + m.call + ")\n}\n"
}

// raceBranch renders a race path's body as the branch every generated
// method starts with: taken when the wrapper's trackHandle has the run's
// scheduler and race detection is on (never without -race).
func raceBranch(body string) string {
	var b strings.Builder
	b.WriteString("\tif rs := v.tc.th.race(); rs != nil {\n")
	for line := range strings.SplitSeq(body, "\n") {
		b.WriteString("\t\t" + line + "\n")
	}
	b.WriteString("\t}\n")
	return b.String()
}

// raceBody is the method's race path with the scheduler and the inner
// filled in: its table entry's, or, when it has none, the inner's call
// through the devmark helper for its arity (RetN for one result, RetNxM
// for M), passing the method value: no closure of the variant's own.
func (m method) raceBody(inner string) string {
	body := m.race
	if body == "" {
		nargs := 0
		if m.call != "" {
			nargs = len(strings.Split(m.call, ","))
		}
		helper := "devmark.Ret" + itoa(nargs)
		if nres := resultCount(m.results); nres > 1 {
			helper += "x" + itoa(nres)
		}
		args := "$S, $I." + m.name
		if m.call != "" {
			args += ", " + m.call
		}
		body = "return " + helper + "(" + args + ")"
	}
	body = strings.ReplaceAll(body, "$S", "rs")
	return strings.ReplaceAll(body, "$I", inner)
}

// resultCount is how many results a result list declares (" error" 1,
// " (int, net.Addr, error)" 3).
func resultCount(results string) int {
	r := strings.TrimSpace(results)
	if r == "" {
		panic("genvariants: a method without results has no race path")
	}
	if !strings.HasPrefix(r, "(") {
		return 1
	}
	return len(strings.Split(r, ","))
}

// The race paths with a buffer or an edge (dst's trackrace.go): a stream
// read records a write of p[:n] and, when an underlying read succeeded
// (raceReadDone: no error, io.EOF, or bytes read), acquires ioSync; a
// stream write release-merges ioSync first and records a read of p[:n]
// after; a datagram's have no ioSync. ReadFrom and WriteTo hand the device
// the program's reader or writer in a shim that runs it as the program's
// code; ReadFrom writes (the release), WriteTo reads (the acquire).
const (
	raceRead       = "n, err := devmark.Ret1x2($S, $I.Read, p)\nraceReadDone($S, p, n, err, true)\nreturn n, err"
	raceReadAt     = "n, err := devmark.Ret2x2($S, $I.ReadAt, p, off)\nraceReadDone($S, p, n, err, true)\nreturn n, err"
	raceWrite      = "$S.RaceIOWrite()\nn, err := devmark.Ret1x2($S, $I.Write, p)\nraceWriteDone(p, n)\nreturn n, err"
	raceWriteAt    = "$S.RaceIOWrite()\nn, err := devmark.Ret2x2($S, $I.WriteAt, p, off)\nraceWriteDone(p, n)\nreturn n, err"
	racePCReadFrom = "n, addr, err := devmark.Ret1x3($S, $I.ReadFrom, p)\nraceReadDone($S, p, n, err, false)\nreturn n, addr, err"
	racePCWriteTo  = "n, err := devmark.Ret2x2($S, $I.WriteTo, p, addr)\nraceWriteDone(p, n)\nreturn n, err"
	raceReadFrom   = "$S.RaceIOWrite()\nreturn devmark.Ret1x2($S, $I.ReadFrom, newProgReader($S, r))"
	raceWriteTo    = "n, err := devmark.Ret1x2($S, $I.WriteTo, newProgWriter($S, w))\nif err == nil {\n\t$S.RaceIORead()\n}\nreturn n, err"
	raceWriteStr   = "$S.RaceIOWrite()\nreturn devmark.Ret1x2($S, $I.WriteString, s)"
)

// quietAfterClose are the accessors that work on a closed handle in the
// standard library (os.File.Name, net.Conn's addresses, a listener's
// Addr): the use-after-close hook leaves them out.
var quietAfterClose = map[string]bool{"Name": true, "LocalAddr": true, "RemoteAddr": true, "Addr": true}

// fakeDecl renders the method on a fake type (receiver "f"), counting
// the call. fake is the body, one line or several; gofmt fixes the
// indentation of the multiline ones.
func (m method) fakeDecl(recv string) string {
	body := m.fake
	// Every fake call notes whether it ran inside a device call (the race
	// path's devmark.Call): the forward test checks it both ways.
	if strings.Contains(body, "\n") {
		body = "f.mark()\n" + body
	} else {
		body = "f.mark(); " + body
	}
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
	intercept   map[string]string // method -> generated body (listener Accept, race path included)
	// stateFields are variant struct fields beyond inner and tc (the
	// listener's recorded address and accept counter); ctorState are
	// the constructor's assignments to them.
	stateFields []string
	ctorState   []string
	// ctorLink is the statement the constructor runs when the run keeps
	// its links (th.lg != nil).
	ctorLink   string
	optional   []optionalSpec
	boundary   []boundarySpec
	fakeFields []string // extra fake-base field declarations (the listener's queue)
	fakeDoc    []string
	countsDoc  []string
	testDoc    []string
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
		{name: "Read", params: "(p []byte)", call: "p", results: " (int, error)", fake: "f.nRead++; return 0, nil", race: raceRead},
		{name: "Write", params: "(p []byte)", call: "p", results: " (int, error)", fake: "f.nWrite++; return len(p), nil", race: raceWrite},
		{name: "SetDeadline", params: "(t time.Time)", call: "t", results: " error", fake: "f.nSetDeadline++; return nil"},
		{name: "SetReadDeadline", params: "(t time.Time)", call: "t", results: " error", fake: "f.nSetReadDeadline++; return nil"},
		{name: "SetWriteDeadline", params: "(t time.Time)", call: "t", results: " error", fake: "f.nSetWriteDeadline++; return nil"},
		{name: "LocalAddr", params: "", call: "", results: " net.Addr", fake: "f.nLocalAddr++; return &net.TCPAddr{}"},
		{name: "RemoteAddr", params: "", call: "", results: " net.Addr", fake: "f.nRemoteAddr++; return &net.TCPAddr{}"},
		{name: "Close", params: "", call: "", results: " error", fake: "f.nClose++; f.closed = true; return nil", hook: "v.tc.close()"},
	},
	optional: []optionalSpec{
		{
			name: "io.ReaderFrom", iface: "io.ReaderFrom", field: "rf",
			methods: []method{{name: "ReadFrom", params: "(r io.Reader)", call: "r", results: " (int64, error)", fake: "f.nReadFrom++; return 0, nil", race: raceReadFrom}},
		},
		{
			name: "io.WriterTo", iface: "io.WriterTo", field: "wt",
			methods: []method{{name: "WriteTo", params: "(w io.Writer)", call: "w", results: " (int64, error)", fake: "f.nWriteTo++; return 0, nil", race: raceWriteTo}},
		},
		{
			name: "io.StringWriter", iface: "io.StringWriter", field: "sw",
			methods: []method{{name: "WriteString", params: "(s string)", call: "s", results: " (int, error)", fake: "f.nWriteString++; return 0, nil", race: raceWriteStr}},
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
	ctorLink:   "v.tc.fl = newFileLink(th, name)",
	innerArg:   "f",
	ret:        "File",
	kindConst:  "resourcetrack.KindFile",
	baseMethods: []method{
		{name: "Read", params: "(p []byte)", call: "p", results: " (int, error)", fake: "f.nRead++; return 0, nil", race: raceRead},
		{name: "Write", params: "(p []byte)", call: "p", results: " (int, error)", fake: "f.nWrite++; return len(p), nil", race: raceWrite},
		{name: "ReadAt", params: "(p []byte, off int64)", call: "p, off", results: " (int, error)", fake: "f.nReadAt++; return 0, nil", race: raceReadAt},
		{name: "WriteAt", params: "(p []byte, off int64)", call: "p, off", results: " (int, error)", fake: "f.nWriteAt++; return len(p), nil", race: raceWriteAt},
		{name: "Seek", params: "(offset int64, whence int)", call: "offset, whence", results: " (int64, error)", fake: "f.nSeek++; return 0, nil"},
		{name: "Close", params: "", call: "", results: " error", fake: "f.nClose++; f.closed = true; return nil", hook: "v.tc.close()"},
		{name: "Name", params: "", call: "", results: " string", fake: `f.nName++; return "fake"`},
		{name: "Stat", params: "", call: "", results: " (fs.FileInfo, error)", fake: "f.nStat++; return nil, nil"},
		{name: "Sync", params: "", call: "", results: " error", fake: "f.nSync++; return nil"},
		{name: "Truncate", params: "(size int64)", call: "size", results: " error", fake: "f.nTruncate++; return nil"},
		{name: "ReadDir", params: "(n int)", call: "n", results: " ([]fs.DirEntry, error)", fake: "f.nReadDir++; return nil, nil"},
	},
	optional: []optionalSpec{
		{
			name: "io.ReaderFrom", iface: "io.ReaderFrom", field: "rf",
			methods: []method{{name: "ReadFrom", params: "(r io.Reader)", call: "r", results: " (int64, error)", fake: "f.nReadFrom++; return 0, nil", race: raceReadFrom}},
		},
		{
			name: "io.WriterTo", iface: "io.WriterTo", field: "wt",
			methods: []method{{name: "WriteTo", params: "(w io.Writer)", call: "w", results: " (int64, error)", fake: "f.nWriteTo++; return 0, nil", race: raceWriteTo}},
		},
		{
			name: "io.StringWriter", iface: "io.StringWriter", field: "sw",
			methods: []method{{name: "WriteString", params: "(s string)", call: "s", results: " (int, error)", fake: "f.nWriteString++; return 0, nil", race: raceWriteStr}},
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
		{name: "ReadFrom", params: "(p []byte)", call: "p", results: " (int, net.Addr, error)", fake: "f.nReadFrom++; return 0, nil, nil", race: racePCReadFrom},
		{name: "WriteTo", params: "(p []byte, addr net.Addr)", call: "p, addr", results: " (int, error)", fake: "f.nWriteTo++; return len(p), nil", race: racePCWriteTo},
		{name: "LocalAddr", params: "", call: "", results: " net.Addr", fake: "f.nLocalAddr++; return &net.UDPAddr{}"},
		{name: "SetDeadline", params: "(t time.Time)", call: "t", results: " error", fake: "f.nSetDeadline++; return nil"},
		{name: "SetReadDeadline", params: "(t time.Time)", call: "t", results: " error", fake: "f.nSetReadDeadline++; return nil"},
		{name: "SetWriteDeadline", params: "(t time.Time)", call: "t", results: " error", fake: "f.nSetWriteDeadline++; return nil"},
		{name: "Close", params: "", call: "", results: " error", fake: "f.nClose++; f.closed = true; return nil", hook: "v.tc.close()"},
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
		{name: "Close", params: "", call: "", results: " error", fake: "f.nClose++; f.closed = true; return nil", hook: "v.tc.close()"},
		{name: "Addr", params: "", call: "", results: " net.Addr", fake: "f.nAddr++; return &net.TCPAddr{}"},
	},
	intercept: map[string]string{
		"Accept": `	v.tc.use("Accept")
	var c net.Conn
	var err error
	k := v.tc.th.linkBegin()
	if rs := v.tc.th.race(); rs != nil {
		c, err = devmark.Ret0x2(rs, v.inner.Accept)
	} else {
		c, err = v.inner.Accept()
	}
	if err != nil {
		return nil, err
	}
	// The entry's name comes from the user's arguments only (the
	// listener's recorded address and the accept's ordinal): asking
	// the conn's RemoteAddr would be a device call the user never
	// made. The mutex is never held across a forwarded call, and its
	// sync is hidden from race detection (trackSync).
	sched.RaceOff()
	v.tc.mu.Lock()
	v.accepts++
	ordinal := v.accepts
	v.tc.mu.Unlock()
	sched.RaceOn()
	return v.tc.th.linkAccepted(newTrackedConn(v.tc.th, acceptName(v.addr, ordinal), c), v.tc.ll, k), nil`,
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

// setLink puts a link hook on the method named name among ms.
func setLink(ms []method, name string, l *linkSpec) {
	for i := range ms {
		if ms[i].name == name {
			ms[i].link = l
			return
		}
	}
	panic("genvariants: no method " + name + " to hook")
}

// The link layer's hooks (dst/links.go), one per method that a link needs
// to see: a connection's calls, a packet connection's, a file's.
func init() {
	const begin = "tok := lk.begin()"
	c := connKind.baseMethods
	setLink(c, "Read", lk("cl", begin, "lk.readEnd(tok, p, $R)"))
	setLink(c, "Write", lk("cl", "tok := lk.writeBegin(p)", "lk.writeEnd(tok, $R)"))
	setLink(c, "SetDeadline", lk("cl", "lk.deadline(true, true)", ""))
	setLink(c, "SetReadDeadline", lk("cl", "lk.deadline(true, false)", ""))
	setLink(c, "SetWriteDeadline", lk("cl", "lk.deadline(false, true)", ""))
	setLink(c, "Close", lk("cl", "lk.closeCall(false)", ""))
	o := connKind.optional
	setLink(o[0].methods, "ReadFrom", lk("cl", begin, "lk.readFromEnd(tok, $R)"))
	setLink(o[1].methods, "WriteTo", lk("cl", begin, "lk.writeToEnd(tok, $R)"))
	setLink(o[2].methods, "WriteString", lk("cl", "tok := lk.writeStringBegin(s)", "lk.writeEnd(tok, $R)"))
	setLink(o[3].methods, "CloseWrite", lk("cl", "lk.closeCall(true)", ""))
	for _, op := range []struct{ name, post string }{
		{"Read", "Read"}, {"Write", "Write"}, {"ReadAt", "ReadAt"}, {"WriteAt", "WriteAt"}, {"Seek", "Seek"},
		{"Stat", "Stat"}, {"Sync", "Sync"}, {"Truncate", "Truncate"}, {"ReadDir", "ReadDir"},
	} {
		setLink(fileKind.baseMethods, op.name, lk("fl", begin, "lk.end(tok, \""+op.post+"\")"))
	}
	p := packetConnKind.baseMethods
	setLink(p, "ReadFrom", lk("pl", begin, "lk.readFromEnd(tok, p, $R)"))
	setLink(p, "WriteTo", lk("pl", begin, "lk.writeToEnd(tok, p, addr, $R)"))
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
	b.WriteString("// the stored inner, Close the one interception, and each with\n")
	b.WriteString("// race detection's path (trackrace.go). Regenerate with go\n")
	b.WriteString("// generate ./dst after changing a table.\n\n")
	b.WriteString("package dst\n\nimport (\n")
	b.WriteString("\t\"io\"\n\t\"io/fs\"\n\t\"net\"\n\t\"time\"\n\n")
	b.WriteString("\t\"github.com/prince776/go-dst-kit/internal/devmark\"\n")
	b.WriteString("\t\"github.com/prince776/go-dst-kit/internal/resourcetrack\"\n")
	b.WriteString("\t\"github.com/prince776/go-dst-kit/internal/sched\"\n)\n\n")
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
	// Base methods, explicit forwards (Close hooked, Accept intercepted).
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
	// raceSched: asDev reads the race path's scheduler off any wrapper.
	b.WriteString("func (v *" + vt + ") raceSched() *sched.Scheduler { return v.tc.th.race() }\n\n")
	// closeState: the link layer reaches a handle's state through it.
	b.WriteString("func (v *" + vt + ") closeState() *trackClose { return &v.tc }\n\n")
	return b.String()
}

func renderSelector(k *kindSpec) string {
	var b strings.Builder
	for _, line := range k.ctorDoc {
		b.WriteString(line + "\n")
	}
	params := strings.Join(k.ctorParams, ", ")
	b.WriteString("func " + k.ctor + "(" + params + ") " + k.ret + " {\n")
	b.WriteString("\tth.noteDevice(" + k.innerArg + ") // race detection's device types; nothing otherwise\n")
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
	if k.ctorLink != "" {
		b.WriteString("\t\tif th.lg != nil {\n\t\t\t" + k.ctorLink + "\n\t\t}\n")
	}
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
