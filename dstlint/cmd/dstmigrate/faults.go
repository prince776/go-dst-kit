package main

// dstmigrate -faults: moves a package's tests from dsttest's fault struct
// (Faults{Crash: true, ...}, Swarm, the interval methods) to package fault
// (a Mix of fault names), the timeline and Harness.On, Rate and Settings.
//
// It works on syntax alone, file by file, since code written for the old
// API no longer type-checks against the new one: it finds what to rewrite
// by dsttest's import name, the struct's field names, and the variables,
// parameters and fields declared as (or from) a dsttest.Faults or a
// Swarm. What it can't rewrite exactly it leaves, and reports with its
// position for a person to finish.

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/tools/go/ast/astutil"
)

const (
	dsttestPath = "github.com/prince776/go-dst-kit/dsttest"
	faultPath   = "github.com/prince776/go-dst-kit/fault"
	faultsPath  = "github.com/prince776/go-dst-kit/faults"
)

// faultFields are the old Faults struct's fields: each the fault names it
// enabled, or a family (faults.Gray...).
var faultFields = map[string][]string{
	"Crash":       {`"host.power-loss"`},
	"Kill":        {`"process.kill"`},
	"Partition":   {`"link.cut"`},
	"Pause":       {`"host.pause"`},
	"Points":      {`fault.Points`},
	"Services":    {`"service.outage"`},
	"DiskErrors":  {`"disk.full"`, `"disk.errors"`},
	"Loss":        {`"host.lose"`},
	"MassRestart": {`"host.mass-restart"`},
	"Corrupt":     {`"disk.corrupt"`},
	"Disk":        {`faults.Disk...`},
	"Network":     {`faults.Network...`},
	"Gray":        {`faults.Gray...`},
}

// faultFieldName is the one fault a field's read asks about (Mix.Enables);
// the families have none.
var faultFieldName = map[string]string{
	"Crash": "host.power-loss", "Kill": "process.kill", "Partition": "link.cut", "Pause": "host.pause",
	"Services": "service.outage", "DiskErrors": "disk.full", "Loss": "host.lose", "MassRestart": "host.mass-restart",
	"Corrupt": "disk.corrupt",
}

// Old Swarm fields: those now in Settings, the rates (Harness.Rate), and
// those that only say whether a fault is on (Harness.On, when compared
// with zero or used as a condition).
var (
	swarmSettings = map[string]bool{"MinLatency": true, "MeanLatency": true, "DiskOrdered": true, "SyncLatency": true,
		"EIOLatency": true, "NoSpaceLatency": true, "PCTDepth": true, "PCTHorizon": true, "Start": true}
	swarmRates = map[string]string{
		"CloseErrProb": "disk.errors.close", "DirSyncErrProb": "disk.errors.dir-fsync", "DiskHoleProb": "disk.holes",
		"HealResetProb": "link.heal-reset", "IOCrashProb": "disk.power-loss-in-io", "LossyLinkShare": "link.lossy",
		"MetaErrProb": "disk.errors.meta", "MetaNoSpaceProb": "disk.errors.no-space", "ReadErrProb": "disk.errors.read",
		"ResetProb": "link.reset", "SlowDiskShare": "disk.slow", "SlowLinkShare": "link.slow", "SyncErrProb": "disk.errors.fsync",
		"TornWriteProb": "disk.torn", "UDPBlockShare": "link.udp-block", "UDPDupProb": "link.udp-dup", "UDPLossProb": "link.udp-loss",
		"WriteErrProb": "disk.errors.write",
	}
	// swarmNum are the fields Harness.FaultSettings has: the fault, and
	// the setting.
	swarmNum = map[string][2]string{
		"CrashEvery": {"host.power-loss", "Every"}, "PartitionEvery": {"link.cut", "Every"}, "PartitionFor": {"link.cut", "Lasting"},
		"PauseEvery": {"host.pause", "Every"}, "PauseFor": {"host.pause", "Lasting"}, "OutageEvery": {"service.outage", "Every"},
		"OutageFor": {"service.outage", "Lasting"}, "LossEvery": {"host.lose", "Every"}, "FullEvery": {"disk.full", "Every"},
		"CorruptEvery": {"disk.corrupt", "Every"}, "MassRestartEvery": {"host.mass-restart", "Every"},
		"MassRestartDown": {"host.mass-restart", "Lasting"}, "DiskStallEvery": {"disk.stall", "Every"}, "DiskStallMax": {"disk.stall", "Lasting"},
		"SlowStall": {"host.slow", "Lasting"}, "SlowStallEvery": {"host.slow", "Every"}, "SlowLinkMean": {"link.slow", "Size"},
		"LinkLossProb": {"link.lossy", "Level"}, "SlowDiskFactor": {"disk.slow", "Level"},
	}
	swarmOn = map[string][]string{
		"CrashEvery": {"host.power-loss", "process.kill"}, "KillShare": {"process.kill"},
		"PartitionEvery": {"link.cut"}, "PartitionFor": {"link.cut"}, "PauseEvery": {"host.pause"}, "PauseFor": {"host.pause"},
		"OutageEvery": {"service.outage"}, "OutageFor": {"service.outage"}, "LossEvery": {"host.lose"}, "FullEvery": {"disk.full"},
		"CorruptEvery": {"disk.corrupt"}, "MassRestartEvery": {"host.mass-restart"}, "MassRestartShare": {"host.mass-restart"},
		"MassRestartSpread": {"host.mass-restart"}, "MassRestartDown": {"host.mass-restart"},
		"DiskStallShare": {"disk.stall"}, "DiskStallEvery": {"disk.stall"}, "DiskStallMax": {"disk.stall"},
		"DiskUnorderedDirs": {"disk.dirs-unordered"}, "SlowMachineShare": {"host.slow"}, "SlowStall": {"host.slow"},
		"SlowStallEvery": {"host.slow"}, "SlowLinkMean": {"link.slow"}, "LinkLossProb": {"link.lossy"}, "SlowDiskFactor": {"disk.slow"},
	}
)

// oldMarkers are the runner's markers that were renamed: each fault's is
// now "fault: NAME". In an Expect list only, "network partitioned" and
// "machine paused" (which the test's own Partition and Pause still mark,
// but faults no longer do) become the faults' markers.
var (
	oldMarkers = map[string]string{
		"a disk filled up": "fault: disk.full", "a disk stalled": "fault: disk.stall", "a slow machine stalled": "fault: host.slow",
		"fault: a machine crashed": "fault: host.power-loss", "fault: a machine lost power inside an I/O call": "fault: disk.power-loss-in-io",
		"fault: a machine paused": "fault: host.pause", "fault: a machine was lost for good": "fault: host.lose",
		"fault: the network partitioned": "fault: link.cut", "mass restart": "fault: host.mass-restart", "service outage": "fault: service.outage",
	}
	expectMarkers = map[string]string{"network partitioned": "fault: link.cut", "machine paused": "fault: host.pause"}
)

// commentRef is a Faults field named in prose ("(Faults.Loss)"), and
// faultsInProse what it is now.
var (
	commentRef    = regexp.MustCompile(`\b(?:dsttest\.)?Faults\.(Crash|Kill|Partition|Pause|Points|Services|DiskErrors|Loss|MassRestart|Corrupt|Disk|Network|Gray)\b`)
	faultsInProse = map[string]string{"Crash": "host.power-loss", "Kill": "process.kill", "Partition": "link.cut", "Pause": "host.pause",
		"Points": "fault.Points", "Services": "service.outage", "DiskErrors": "disk.full and disk.errors", "Loss": "host.lose",
		"MassRestart": "host.mass-restart", "Corrupt": "disk.corrupt", "Disk": "faults.Disk", "Network": "faults.Network", "Gray": "faults.Gray"}
)

// faultRef and faultsRef find the packages' names in an expression.
var faultRef, faultsRef = regexp.MustCompile(`\bfault\.`), regexp.MustCompile(`\bfaults\.`)

// faultsMigrator rewrites one directory's files.
type faultsMigrator struct {
	fset                *token.FileSet
	dt                  string          // dsttest's import name in the file
	vars                map[string]bool // names declared as (or from) a dsttest.Faults, package-wide
	swarms              map[string]ast.Expr
	notes               []string
	changed             bool
	file                *ast.File
	useFault, useFaults bool
	faultsName          string // the faults package's name in the file
	// pending are comparisons to replace when the walk gets back up to
	// them (a Swarm field compared with zero becomes Harness.On).
	pending map[*ast.BinaryExpr]ast.Expr
	content []byte // the file's source
	edits   []edit
}

// An edit replaces the source from pos to end.
type edit struct {
	pos, end token.Pos
	text     string
}

// edited reports whether an edit covers pos.
func (m *faultsMigrator) edited(pos token.Pos) bool {
	for _, e := range m.edits {
		if e.pos <= pos && pos < e.end {
			return true
		}
	}
	return false
}

func (m *faultsMigrator) replace(n ast.Node, e ast.Expr) {
	m.edits = append(m.edits, edit{n.Pos(), n.End(), m.src(e)})
	m.changed = true
}

// apply is the file's source with the edits made (an edit inside another
// one is dropped: the outer one rewrote it), gofmt'ed.
func (m *faultsMigrator) apply() ([]byte, error) {
	es := slices.Clone(m.edits)
	slices.SortStableFunc(es, func(a, b edit) int {
		if a.pos != b.pos {
			return int(a.pos - b.pos)
		}
		return int(b.end - a.end)
	})
	var kept []edit
	for _, e := range es {
		if n := len(kept); n > 0 && e.pos < kept[n-1].end {
			continue // inside the previous one
		}
		kept = append(kept, e)
	}
	tf := m.fset.File(m.file.Pos())
	out := slices.Clone(m.content)
	for i := len(kept) - 1; i >= 0; i-- {
		e := kept[i]
		a, b := tf.Offset(e.pos), tf.Offset(e.end)
		if e.text == "" { // a deleted statement: its whole line, if it is alone on it
			la, lb := a, b
			for la > 0 && (out[la-1] == ' ' || out[la-1] == '\t') {
				la--
			}
			for lb < len(out) && (out[lb] == ' ' || out[lb] == '\t') {
				lb++
			}
			if (la == 0 || out[la-1] == '\n') && lb < len(out) && out[lb] == '\n' {
				a, b = la, lb+1
			}
		}
		out = append(out[:a:a], append([]byte(e.text), out[b:]...)...)
	}
	return format.Source(out)
}

func (m *faultsMigrator) note(n ast.Node, format string, args ...any) {
	m.notes = append(m.notes, fmt.Sprintf("%s: %s", m.fset.Position(n.Pos()), fmt.Sprintf(format, args...)))
}

// migrateFaults runs -faults over the packages' directories.
func migrateFaults(patterns []string, dryRun bool) {
	var dirs []string
	for _, p := range patterns {
		rec := strings.HasSuffix(p, "/...")
		root := strings.TrimSuffix(strings.TrimSuffix(p, "/..."), "...")
		if root == "" {
			root = "."
		}
		if !rec {
			dirs = append(dirs, root)
			continue
		}
		filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || !d.IsDir() {
				return nil
			}
			if b := d.Name(); path != root && (b == "vendor" || b == "testdata" || strings.HasPrefix(b, ".") || strings.HasPrefix(b, "_")) {
				return filepath.SkipDir
			}
			dirs = append(dirs, path)
			return nil
		})
	}
	var notes []string
	for _, dir := range dirs {
		notes = append(notes, migrateFaultsDir(dir, dryRun)...)
	}
	for _, n := range notes {
		fmt.Fprintln(os.Stderr, n)
	}
}

func migrateFaultsDir(dir string, dryRun bool) []string {
	fset := token.NewFileSet()
	ents, _ := os.ReadDir(dir)
	type src struct {
		name string
		f    *ast.File
	}
	var files []src
	for _, e := range ents {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") {
			continue
		}
		name := filepath.Join(dir, e.Name())
		f, err := parser.ParseFile(fset, name, nil, parser.ParseComments)
		if err != nil {
			return []string{fmt.Sprintf("%s: %v (skipped)", name, err)}
		}
		if importName(f, dsttestPath) != "" {
			files = append(files, src{name, f})
		}
	}
	// Pass 1: the names declared as Faults, package-wide (by package
	// name: a directory's external tests are another package), twice so
	// that a copy declared before its source (in another file) is found.
	vars := map[string]map[string]bool{}
	for _, s := range append(slices.Clone(files), files...) {
		pk := s.f.Name.Name
		if vars[pk] == nil {
			vars[pk] = map[string]bool{}
		}
		collectFaultsNames(s.f, importName(s.f, dsttestPath), vars[pk])
	}
	var notes []string
	for _, s := range files {
		content, _ := os.ReadFile(s.name)
		m := &faultsMigrator{fset: fset, dt: importName(s.f, dsttestPath), vars: vars[s.f.Name.Name], file: s.f, content: content}
		m.rewrite()
		notes = append(notes, m.notes...)
		if !m.changed {
			continue
		}
		out, err := m.apply()
		if err == nil {
			out, err = addImports(out, m)
		}
		if err != nil {
			notes = append(notes, fmt.Sprintf("%s: %v (not written)", s.name, err))
			continue
		}
		buf := bytes.NewBuffer(out)
		if dryRun {
			fmt.Printf("// %s\n%s", s.name, buf.Bytes())
			continue
		}
		if err := os.WriteFile(s.name, buf.Bytes(), 0o644); err != nil {
			notes = append(notes, err.Error())
		}
	}
	return notes
}

// importName is the name the file imports path under ("" if it doesn't).
func importName(f *ast.File, path string) string {
	for _, im := range f.Imports {
		if p, _ := strconv.Unquote(im.Path.Value); p == path {
			if im.Name != nil {
				return im.Name.Name
			}
			return path[strings.LastIndex(path, "/")+1:]
		}
	}
	return ""
}

// isSel reports whether e is pkg.name.
func isSel(e ast.Expr, pkg, name string) bool {
	s, ok := e.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	x, ok := s.X.(*ast.Ident)
	return ok && x.Name == pkg && s.Sel.Name == name
}

// collectFaultsNames adds to names every variable, parameter and struct
// field declared with type dt.Faults or from dt.AllFaults or a dt.Faults
// literal.
func collectFaultsNames(f *ast.File, dt string, names map[string]bool) {
	isFaults := func(e ast.Expr) bool {
		switch x := e.(type) {
		case *ast.CompositeLit:
			return isSel(x.Type, dt, "Faults")
		case *ast.CallExpr: // func() dsttest.Faults { ... }()
			if fl, ok := x.Fun.(*ast.FuncLit); ok && fl.Type.Results != nil && len(fl.Type.Results.List) == 1 {
				return isSel(fl.Type.Results.List[0].Type, dt, "Faults")
			}
		}
		if id, ok := e.(*ast.Ident); ok {
			return names[id.Name] // a copy of one
		}
		return isSel(e, dt, "AllFaults")
	}
	ast.Inspect(f, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.Field:
			if isSel(x.Type, dt, "Faults") {
				for _, id := range x.Names {
					names[id.Name] = true
				}
			}
		case *ast.ValueSpec:
			if x.Type != nil && isSel(x.Type, dt, "Faults") {
				for _, id := range x.Names {
					names[id.Name] = true
				}
			}
			for i, v := range x.Values {
				if i < len(x.Names) && isFaults(v) {
					names[x.Names[i].Name] = true
				}
			}
		case *ast.AssignStmt:
			if x.Tok == token.DEFINE && len(x.Lhs) == len(x.Rhs) {
				for i, l := range x.Lhs {
					if id, ok := l.(*ast.Ident); ok && isFaults(x.Rhs[i]) {
						names[id.Name] = true
					}
				}
			}
		}
		return true
	})
}

// isFaultsValue reports whether e names a Faults value: a name declared
// as one, or a selector ending .Faults (o.Faults) or in such a name
// (r.faults).
func (m *faultsMigrator) isFaultsValue(e ast.Expr) bool {
	switch x := e.(type) {
	case *ast.Ident:
		return m.vars[x.Name]
	case *ast.SelectorExpr:
		return x.Sel.Name == "Faults" || m.vars[x.Sel.Name]
	case *ast.ParenExpr:
		return m.isFaultsValue(x.X)
	}
	return false
}

// pkgIdent reports whether e is an imported package's name in the file.
func (m *faultsMigrator) pkgIdent(e ast.Expr) bool {
	id, ok := e.(*ast.Ident)
	if !ok {
		return false
	}
	for _, im := range m.file.Imports {
		p, _ := strconv.Unquote(im.Path.Value)
		name := p[strings.LastIndex(p, "/")+1:]
		if im.Name != nil {
			name = im.Name.Name
		}
		if name == id.Name {
			return true
		}
	}
	return false
}

// expr is src as an expression to put in the file: checked to parse, and
// carried as its text.
func (m *faultsMigrator) expr(src string) ast.Expr {
	if _, err := parser.ParseExpr(src); err != nil {
		panic(fmt.Sprintf("dstmigrate: %q: %v", src, err))
	}
	if faultRef.MatchString(src) {
		m.useFault = true
	}
	if faultsRef.MatchString(src) {
		m.useFaults = true
		src = faultsRef.ReplaceAllString(src, m.faultsName+".")
	}
	return &ast.Ident{Name: src}
}

// src is e's text: an expr's, or the file's own.
func (m *faultsMigrator) src(e ast.Expr) string {
	if id, ok := e.(*ast.Ident); ok && !id.Pos().IsValid() {
		return id.Name
	}
	if bl, ok := e.(*ast.BasicLit); ok && !bl.Pos().IsValid() {
		return bl.Value
	}
	tf := m.fset.File(m.file.Pos())
	return string(m.content[tf.Offset(e.Pos()):tf.Offset(e.End())])
}

// mixExpr is the Mix a Faults literal's fields enable, or "" (with a note)
// if a field isn't a plain true or false.
func (m *faultsMigrator) mixExpr(lit *ast.CompositeLit) string {
	on := map[string]bool{}
	for _, el := range lit.Elts {
		kv, ok := el.(*ast.KeyValueExpr)
		k, kok := kv.Key.(*ast.Ident)
		v, vok := kv.Value.(*ast.Ident)
		if !ok || !kok || !vok || (v.Name != "true" && v.Name != "false") || faultFields[k.Name] == nil {
			m.note(lit, "a Faults literal with a field that isn't a plain true or false: rewrite it as a fault.Mix by hand")
			return ""
		}
		if v.Name == "true" {
			on[k.Name] = true
		}
	}
	var names, fams []string
	for _, k := range []string{"Crash", "Kill", "Partition", "Pause", "Points", "Services", "DiskErrors", "Loss", "MassRestart", "Corrupt"} {
		switch {
		case (k == "Crash" || k == "Kill") && on["Crash"] && on["Kill"]:
			if k == "Crash" { // both: one schedule, mixed per run, as before
				names = append(names, `"host.crash"`)
			}
		case on[k]:
			names = append(names, faultFields[k]...)
		}
	}
	// A crash or kill without points slowed the points the test has, so
	// that crashes land between a request's steps: points.latency now.
	if (on["Crash"] || on["Kill"] || on["MassRestart"]) && !on["Points"] {
		names = append(names, `"points.latency"`)
	}
	for _, k := range []string{"Disk", "Network", "Gray"} {
		if on[k] {
			fams = append(fams, faultFields[k][0])
		}
	}
	var expr string
	switch {
	case len(names) > 0:
		expr = "fault.Enable(" + strings.Join(names, ", ") + ")"
	case len(fams) > 0:
		expr, fams = "fault.Enable("+fams[0]+")", fams[1:]
	default:
		return "fault.Mix{}"
	}
	for _, f := range fams {
		expr += ".Enable(" + f + ")"
	}
	// A mass restart's kill share: kills with Kill alone, power loss with
	// Crash alone (or neither), drawn per run with both.
	if on["MassRestart"] {
		switch {
		case on["Kill"] && !on["Crash"]:
			expr += `.Set("host.mass-restart", fault.Level(1, 1))`
		case !on["Kill"]:
			expr += `.Set("host.mass-restart", fault.Level(0, 0))`
		}
	}
	return expr
}

func (m *faultsMigrator) rewrite() {
	dt := m.dt
	m.faultsName = "faults"
	// A variable or parameter "faults" would shadow the package (a
	// struct field wouldn't).
	shadow := func(ids ...*ast.Ident) {
		for _, id := range ids {
			if id != nil && id.Name == "faults" {
				m.faultsName = "dstfaults"
			}
		}
	}
	ast.Inspect(m.file, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.FuncType:
			for _, fl := range []*ast.FieldList{x.Params, x.Results} {
				if fl != nil {
					for _, f := range fl.List {
						shadow(f.Names...)
					}
				}
			}
		case *ast.ValueSpec:
			shadow(x.Names...)
		case *ast.AssignStmt:
			if x.Tok == token.DEFINE {
				for _, l := range x.Lhs {
					if id, ok := l.(*ast.Ident); ok {
						shadow(id)
					}
				}
			}
		case *ast.RangeStmt:
			k, _ := x.Key.(*ast.Ident)
			v, _ := x.Value.(*ast.Ident)
			shadow(k, v)
		}
		return true
	})
	m.swarms = map[string]ast.Expr{}
	// The Swarm variables: name := h.Swarm() (in a tuple too).
	ast.Inspect(m.file, func(n ast.Node) bool {
		if as, ok := n.(*ast.AssignStmt); ok && as.Tok == token.DEFINE && len(as.Lhs) == len(as.Rhs) {
			for i, r := range as.Rhs {
				if h := swarmCall(r); h != nil {
					if id, ok := as.Lhs[i].(*ast.Ident); ok {
						m.swarms[id.Name] = h
					}
				}
			}
		}
		return true
	})
	uses := map[string]int{} // Swarm variables' uses left after the rewrite
	m.pending = map[*ast.BinaryExpr]ast.Expr{}
	astutil.Apply(m.file, nil, func(c *astutil.Cursor) bool {
		switch x := c.Node().(type) {
		case *ast.BinaryExpr:
			if e, ok := m.pending[x]; ok {
				m.replace(x, e)
			}
		case *ast.CompositeLit:
			if isSel(x.Type, dt, "Faults") {
				if e := m.mixExpr(x); e != "" {
					m.replace(x, m.expr(e))
				}
			}
		case *ast.SelectorExpr:
			if isSel(x, dt, "Faults") {
				m.replace(x, m.expr("fault.Mix")) // a literal's type is rewritten with it
				return true
			}
			// Swarm reads.
			if h := m.swarmOf(x.X); h != nil {
				if e := m.swarmField(c, x, h); e != nil && e != ast.Expr(x) {
					m.replace(x, e)
				}
				return true
			}
			// A read of a Faults field (not an assignment's left side,
			// handled at the statement).
			if _, isField := faultFields[x.Sel.Name]; isField && m.isFaultsValue(x.X) && !isAssignLHS(c) {
				if name := faultFieldName[x.Sel.Name]; name != "" {
					read := m.src(x.X) + ".Enables(" + strconv.Quote(name) + ")"
					if x.Sel.Name == "Crash" || x.Sel.Name == "Kill" { // or both, as host.crash
						read = "(" + read + " || " + m.src(x.X) + `.Enables("host.crash"))`
					}
					m.replace(x, m.expr(read))
				} else {
					m.note(x, "a read of Faults.%s (a family): ask Mix.Enables of the fault you mean", x.Sel.Name)
				}
			}
		case *ast.AssignStmt:
			if stmts := m.faultsAssign(x); stmts != nil {
				if _, inBlock := c.Parent().(*ast.BlockStmt); inBlock || isCaseBody(c) {
					m.edits = append(m.edits, edit{x.Pos(), x.End(), strings.Join(stmts, "\n")})
					m.changed = true
				} else {
					m.note(x, "an assignment to Faults fields outside a block: rewrite it as Mix.Enable or Off by hand")
				}
			}
		case *ast.CallExpr:
			if e := m.intervalCall(x); e != nil {
				m.replace(x, e)
			}
		case *ast.BasicLit:
			if x.Kind == token.STRING {
				if e := m.marker(c, x); e != nil {
					m.replace(x, e)
				}
			}
		}
		return true
	})
	// Comments naming a Faults field name its faults now.
	for _, cg := range m.file.Comments {
		for _, c := range cg.List {
			if t := commentRef.ReplaceAllStringFunc(c.Text, func(ref string) string {
				return faultsInProse[commentRef.FindStringSubmatch(ref)[1]]
			}); t != c.Text {
				m.edits = append(m.edits, edit{c.Pos(), c.End(), t})
				m.changed = true
			}
		}
	}
	// Drop the Swarm variables nothing reads any more; report the rest.
	// A use is any of their names outside the edits but where one is
	// declared (name := h.Swarm(), at any depth: in an if's init, or in a
	// function literal that is itself assigned).
	decl := map[*ast.Ident]bool{}
	ast.Inspect(m.file, func(n ast.Node) bool {
		if as, ok := n.(*ast.AssignStmt); ok && as.Tok == token.DEFINE && len(as.Lhs) == len(as.Rhs) {
			for i, l := range as.Lhs {
				if id, ok := l.(*ast.Ident); ok && swarmCall(as.Rhs[i]) != nil {
					decl[id] = true
				}
			}
		}
		return true
	})
	ast.Inspect(m.file, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok && m.swarms[id.Name] != nil && !decl[id] && !m.edited(id.Pos()) {
			uses[id.Name]++
		}
		return true
	})
	astutil.Apply(m.file, nil, func(c *astutil.Cursor) bool {
		as, ok := c.Node().(*ast.AssignStmt)
		if !ok || as.Tok != token.DEFINE || len(as.Lhs) != len(as.Rhs) {
			return true
		}
		var lhs, rhs []ast.Expr
		for i, l := range as.Lhs {
			if id, ok := l.(*ast.Ident); ok && swarmCall(as.Rhs[i]) != nil {
				if uses[id.Name] == 0 {
					m.changed = true
					continue
				}
				m.note(as, "%s (a Swarm) is still used: read Harness.Settings, Rate, On or Summary instead", id.Name)
			}
			lhs, rhs = append(lhs, l), append(rhs, as.Rhs[i])
		}
		switch {
		case len(lhs) == 0:
			m.edits = append(m.edits, edit{as.Pos(), as.End(), ""})
		case len(lhs) < len(as.Lhs):
			var l, r []string
			for i := range lhs {
				l, r = append(l, m.src(lhs[i])), append(r, m.src(rhs[i]))
			}
			m.edits = append(m.edits, edit{as.Pos(), as.End(), strings.Join(l, ", ") + " := " + strings.Join(r, ", ")})
		}
		return true
	})
	// Any Swarm() call left.
	ast.Inspect(m.file, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok && swarmCall(call) != nil && !m.edited(call.Pos()) {
			m.note(call, "Harness.Swarm is gone: read Harness.Settings, Rate, On or Summary instead")
		}
		return true
	})
}

// swarmCall is h in h.Swarm(), else nil.
func swarmCall(e ast.Expr) ast.Expr {
	call, ok := e.(*ast.CallExpr)
	if !ok || len(call.Args) != 0 {
		return nil
	}
	if s, ok := call.Fun.(*ast.SelectorExpr); ok && s.Sel.Name == "Swarm" {
		return s.X
	}
	return nil
}

// swarmOf is the harness of a Swarm expression (h.Swarm(), or a variable
// set from it), else nil.
func (m *faultsMigrator) swarmOf(e ast.Expr) ast.Expr {
	if h := swarmCall(e); h != nil {
		return h
	}
	if id, ok := e.(*ast.Ident); ok {
		return m.swarms[id.Name]
	}
	return nil
}

// swarmField is a Swarm field read's replacement, or nil (with a note).
func (m *faultsMigrator) swarmField(c *astutil.Cursor, x *ast.SelectorExpr, h ast.Expr) ast.Expr {
	hs, f := m.src(h), x.Sel.Name
	switch {
	case swarmSettings[f]:
		return m.expr(hs + ".Settings()." + f)
	case f == "Seed":
		return m.expr(hs + ".Seed()")
	case swarmRates[f] != "":
		return m.expr(hs + ".Rate(" + strconv.Quote(swarmRates[f]) + ")")
	case swarmOn[f] != nil:
		on := func(neg bool) ast.Expr {
			var parts []string
			for _, n := range swarmOn[f] {
				parts = append(parts, hs+".On("+strconv.Quote(n)+")")
			}
			s := strings.Join(parts, " || ")
			if neg {
				if len(parts) > 1 {
					s = "(" + s + ")"
				}
				s = "!" + s
			} else if len(parts) > 1 {
				s = "(" + s + ")"
			}
			return m.expr(s)
		}
		// Compared with zero: the comparison becomes On (done at the
		// comparison, replacing it); a bool field alone is On.
		if b, ok := c.Parent().(*ast.BinaryExpr); ok && isZero(otherSide(b, x)) {
			switch b.Op {
			case token.GTR, token.NEQ:
				m.pending[b] = on(false)
				return x // left as is until the comparison is replaced
			case token.EQL:
				m.pending[b] = on(true)
				return x
			}
		}
		if f == "DiskUnorderedDirs" {
			return on(false)
		}
		if n, ok := swarmNum[f]; ok {
			if f == "CrashEvery" {
				m.note(x, "Swarm.CrashEvery: host.power-loss's mean gap now (process.kill has its own: FaultSettings(\"process.kill\").Every)")
			}
			return m.expr(hs + ".FaultSettings(" + strconv.Quote(n[0]) + ")." + n[1])
		}
	}
	m.note(x, "Swarm.%s has no equivalent: read Harness.Summary(name), Settings or Rate by hand", f)
	return nil
}

// isZero reports whether e is the literal 0.
func isZero(e ast.Expr) bool {
	l, ok := e.(*ast.BasicLit)
	return ok && (l.Value == "0" || l.Value == "0.0")
}

// otherSide is the side of b that isn't x.
func otherSide(b *ast.BinaryExpr, x ast.Expr) ast.Expr {
	if b.X == x {
		return b.Y
	}
	return b.X
}

// isAssignLHS reports whether the cursor's node is on an assignment's
// left side.
func isAssignLHS(c *astutil.Cursor) bool {
	as, ok := c.Parent().(*ast.AssignStmt)
	return ok && c.Name() == "Lhs" && as != nil
}

// isCaseBody reports whether the cursor's statement is in a case's body.
func isCaseBody(c *astutil.Cursor) bool {
	switch c.Parent().(type) {
	case *ast.CaseClause, *ast.CommClause:
		return c.Name() == "Body"
	}
	return false
}

// faultsAssign rewrites x.F = true (or false), one or several, on Faults
// values, into x = x.Enable(names...) (or Off): nil if it isn't one.
func (m *faultsMigrator) faultsAssign(as *ast.AssignStmt) []string {
	if as.Tok != token.ASSIGN || len(as.Lhs) != len(as.Rhs) {
		return nil
	}
	var out []string
	for i, l := range as.Lhs {
		sel, ok := l.(*ast.SelectorExpr)
		v, vok := as.Rhs[i].(*ast.Ident)
		if !ok || faultFields[sel.Sel.Name] == nil || !m.isFaultsValue(sel.X) {
			return nil
		}
		if !vok || v.Name != "true" && v.Name != "false" {
			m.note(as, "Faults.%s set to something other than true or false: rewrite it by hand", sel.Sel.Name)
			return nil
		}
		if f := sel.Sel.Name; f == "Crash" || f == "Kill" {
			out = append(out, m.crashKillAssign(as, sel.X, f, v.Name == "true"))
			continue
		}
		names := slices.Clone(faultFields[sel.Sel.Name])
		method := "Off"
		if v.Name == "true" {
			method = "Enable"
			if sel.Sel.Name == "Crash" || sel.Sel.Name == "Kill" {
				names = append(names, `"points.latency"`)
			}
		}
		x := m.src(sel.X)
		e := m.expr(x + "." + method + "(" + strings.Join(names, ", ") + ")")
		out = append(out, x+" = "+m.src(e))
	}
	return out
}

// crashKillAssign rewrites x.Crash or x.Kill = on. Both on is
// host.crash (one schedule, kills mixed per run), so turning one on
// where the other is on makes it host.crash: statically when x is a copy
// of AllFaults (power loss on, kills off), else by asking the Mix at run
// time. Turning one off where host.crash is on leaves the other kind.
func (m *faultsMigrator) crashKillAssign(as *ast.AssignStmt, xe ast.Expr, field string, on bool) string {
	x := m.src(xe)
	self, other := `"host.power-loss"`, `"process.kill"`
	if field == "Kill" {
		self, other = other, self
	}
	if !on {
		return "if " + x + `.Enables("host.crash") {` + "\n" + x + " = " + x + ".Enable(" + other + ")\n}\n" +
			x + " = " + x + ".Off(" + self + `, "host.crash")`
	}
	both := x + " = " + x + ".Off(" + other + `).Enable("host.crash", "points.latency")`
	alone := x + " = " + x + ".Enable(" + self + `, "points.latency")`
	if field == "Kill" && m.copyOfAllFaults(xe, as.Pos()) {
		return both
	}
	return "if " + x + ".Enables(" + other + ") {\n" + both + "\n} else {\n" + alone + "\n}"
}

// copyOfAllFaults reports whether x (an identifier) was last set, before
// pos in its function, from AllFaults itself.
func (m *faultsMigrator) copyOfAllFaults(xe ast.Expr, pos token.Pos) bool {
	id, ok := xe.(*ast.Ident)
	if !ok {
		return false
	}
	from := false
	var last token.Pos
	ast.Inspect(m.file, func(n ast.Node) bool {
		as, ok := n.(*ast.AssignStmt)
		if !ok || as.Pos() >= pos || as.Pos() < last || len(as.Lhs) != len(as.Rhs) {
			return true
		}
		for i, l := range as.Lhs {
			if lid, ok := l.(*ast.Ident); ok && lid.Name == id.Name {
				last = as.Pos()
				from = m.src(as.Rhs[i]) == m.dt+".AllFaults"
			}
		}
		return true
	})
	return from
}

// intervalCall rewrites the interval methods and Slow: m.Downtime() to
// m.Timeline().Of(dsttest.Down).Intervals() (Pauses: Paused, DiskStalls:
// Stalled), h.Cut(a, b) to h.Timeline().For(a + ">" + b).Of(dsttest.Cut)
// .Intervals(), m.Slow() to m.Faulted("host.slow"). nil if it is none.
func (m *faultsMigrator) intervalCall(call *ast.CallExpr) ast.Expr {
	s, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || m.pkgIdent(s.X) {
		return nil
	}
	x := m.src(s.X)
	of := map[string]string{"Downtime": "Down", "Pauses": "Paused", "DiskStalls": "Stalled"}
	switch {
	case of[s.Sel.Name] != "" && len(call.Args) == 0:
		return m.expr(x + ".Timeline().Of(" + m.dt + "." + of[s.Sel.Name] + ").Intervals()")
	case s.Sel.Name == "Slow" && len(call.Args) == 0:
		return m.expr(x + `.Faulted("host.slow")`)
	case s.Sel.Name == "Cut" && len(call.Args) == 2:
		return m.expr(x + ".Timeline().For(" + m.src(call.Args[0]) + ` + ">" + ` + m.src(call.Args[1]) + ").Of(" + m.dt + ".Cut).Intervals()")
	}
	return nil
}

// marker rewrites a renamed marker's string, nil if it is none.
func (m *faultsMigrator) marker(c *astutil.Cursor, lit *ast.BasicLit) ast.Expr {
	v, err := strconv.Unquote(lit.Value)
	if err != nil {
		return nil
	}
	nv, ok := oldMarkers[v]
	if v == "fault: a machine crashed" { // a crash or a kill: the fault the file's tests take machines down by
		nv = m.crashMarker()
	}
	if !ok && strings.HasPrefix(v, "fault: silent corruption (") {
		nv, ok = strings.TrimPrefix(v, "fault: "), true
	}
	if !ok {
		if call, isCall := c.Parent().(*ast.CallExpr); isCall {
			if s, isSel := call.Fun.(*ast.SelectorExpr); isSel && s.Sel.Name == "Expect" {
				nv, ok = expectMarkers[v]
			}
		}
	}
	if v == "network partitioned one way" {
		m.note(lit, `the marker "network partitioned one way" is gone (link.cut's one-way cuts have none): drop it, or enable link.cut-one-way and use "fault: link.cut-one-way"`)
	}
	if !ok {
		return nil
	}
	m.note(lit, "marker %q is now %q", v, nv)
	return &ast.BasicLit{Kind: token.STRING, Value: strconv.Quote(nv)}
}

// crashMarker is the marker of the fault the file takes machines down
// by: host.crash where it turns Crash and Kill on (anywhere), process.kill
// where only Kill, else host.power-loss (AllFaults' Crash).
func (m *faultsMigrator) crashMarker() string {
	crash, kill := false, false
	ast.Inspect(m.file, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.KeyValueExpr:
			k, kok := x.Key.(*ast.Ident)
			v, vok := x.Value.(*ast.Ident)
			if kok && vok && v.Name == "true" {
				crash = crash || k.Name == "Crash"
				kill = kill || k.Name == "Kill"
			}
		case *ast.AssignStmt:
			for i, l := range x.Lhs {
				sel, sok := l.(*ast.SelectorExpr)
				if i >= len(x.Rhs) || !sok {
					continue
				}
				if v, vok := x.Rhs[i].(*ast.Ident); vok && v.Name == "true" {
					crash = crash || sel.Sel.Name == "Crash"
					kill = kill || sel.Sel.Name == "Kill"
				}
			}
		case *ast.SelectorExpr:
			if id, ok := x.X.(*ast.Ident); ok && id.Name == m.dt && x.Sel.Name == "AllFaults" {
				crash = true
			}
		}
		return true
	})
	switch {
	case crash && kill:
		return "fault: host.crash"
	case kill:
		return "fault: process.kill"
	}
	return "fault: host.power-loss"
}

// addImports adds the imports the edits use to src.
func addImports(src []byte, m *faultsMigrator) ([]byte, error) {
	if !m.useFault && !m.useFaults {
		return src, nil
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "", src, parser.ParseComments)
	if err != nil {
		return nil, err
	}
	if m.useFault {
		astutil.AddImport(fset, f, faultPath)
	}
	if m.useFaults {
		if m.faultsName == "faults" {
			astutil.AddImport(fset, f, faultsPath)
		} else {
			astutil.AddNamedImport(fset, f, m.faultsName, faultsPath)
		}
	}
	var buf bytes.Buffer
	if err := format.Node(&buf, fset, f); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
