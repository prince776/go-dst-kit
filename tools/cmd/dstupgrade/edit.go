package main

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/tools/go/ast/astutil"
	"golang.org/x/tools/go/packages"
)

// An edit replaces src[start:end] with text.
type edit struct {
	start, end int
	text       string
}

// A fileEdits is one file's edits and the imports they need.
type fileEdits struct {
	src     []byte
	edits   []edit
	imports map[string]string // path to name ("" for the default)
	notes   map[string]string // "file:line" to what the rewrite there leaves for the user
	taken   map[string]bool   // variable names a rewrite already used in the file
}

// An editor collects edits over a load's packages and applies them.
type editor struct {
	dir   string
	files map[string]*fileEdits
	notes map[string]string // the rewrites' notes, kept across passes
}

func newEditor(dir string, notes map[string]string) *editor {
	return &editor{dir: dir, files: map[string]*fileEdits{}, notes: notes}
}

func (ed *editor) file(name string) *fileEdits {
	f := ed.files[name]
	if f == nil {
		src, err := os.ReadFile(name)
		if err != nil {
			return nil
		}
		f = &fileEdits{src: src, imports: map[string]string{}, notes: map[string]string{}, taken: map[string]bool{}}
		ed.files[name] = f
	}
	return f
}

// add records an edit unless it overlaps one already there (the next pass
// does it, on the result of this one) or repeats it (a file in two loads).
func (f *fileEdits) add(e edit) {
	for _, o := range f.edits {
		if o == e {
			return
		}
		if e.start < o.end && o.start < e.end || e.start == e.end && e.start == o.start {
			return
		}
	}
	f.edits = append(f.edits, e)
}

// apply writes every file with edits, adds the imports they need and
// formats it. It returns how many files it changed.
func (ed *editor) apply() (int, error) {
	n := 0
	for _, name := range sortedKeys(ed.files) {
		f := ed.files[name]
		for k, v := range f.notes {
			ed.notes[k] = v
		}
		if len(f.edits) == 0 {
			delete(ed.files, name)
			continue
		}
		slices.SortFunc(f.edits, func(a, b edit) int { return b.start - a.start })
		src := slices.Clone(f.src)
		for _, e := range f.edits {
			src = slices.Concat(src[:e.start], []byte(e.text), src[e.end:])
		}
		out, err := finish(name, src, f.imports)
		if err != nil {
			return n, err
		}
		if bytes.Equal(out, f.src) {
			delete(ed.files, name)
			continue
		}
		if err := os.WriteFile(name, out, 0o644); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// finish adds imports to src and formats it.
func finish(name string, src []byte, imports map[string]string) ([]byte, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, name, src, parser.ParseComments)
	if err != nil {
		return nil, fmt.Errorf("%s: the rewrite doesn't parse (a bug in dstupgrade): %v", name, err)
	}
	for _, path := range sortedKeys(imports) {
		astutil.AddNamedImport(fset, file, imports[path], path)
	}
	dropUnused(fset, file)
	var b bytes.Buffer
	if err := format.Node(&b, fset, file); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// moveFileImports rewrites one file's moved import paths and its
// //dst:ok comments: the new source, or nil if nothing changed.
func moveFileImports(name string, src []byte) ([]byte, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, name, src, parser.ParseComments)
	if err != nil {
		return nil, nil // not ours to fix; the load reports it
	}
	var edits []edit
	for _, g := range file.Comments {
		for _, c := range g.List {
			if nc := okComment(c.Text); nc != c.Text {
				edits = append(edits, edit{fset.Position(c.Pos()).Offset, fset.Position(c.End()).Offset, nc})
			}
		}
	}
	for _, im := range file.Imports {
		p, err := strconv.Unquote(im.Path.Value)
		if err != nil {
			continue
		}
		if np := movePath(p); np != p {
			edits = append(edits, edit{fset.Position(im.Path.Pos()).Offset, fset.Position(im.Path.End()).Offset, strconv.Quote(np)})
		}
	}
	if len(edits) == 0 {
		return nil, nil
	}
	slices.SortFunc(edits, func(a, b edit) int { return b.start - a.start })
	for _, e := range edits {
		src = slices.Concat(src[:e.start], []byte(e.text), src[e.end:])
	}
	return finish(name, src, nil)
}

// pkg collects one package's edits.
func (ed *editor) pkg(p *packages.Package) {
	if p.TypesInfo == nil {
		return
	}
	for _, file := range p.Syntax {
		name := p.Fset.File(file.Pos()).Name()
		if !strings.HasPrefix(name, ed.dir+string(filepath.Separator)) {
			continue // generated, or outside the module
		}
		f := ed.file(name)
		if f == nil {
			continue
		}
		r := &rewrite{ed: ed, p: p, info: p.TypesInfo, fset: p.Fset, file: file, f: f}
		for _, e := range p.TypeErrors {
			if e.Fset == p.Fset || e.Fset == nil {
				r.errs = append(r.errs, e.Pos)
			}
		}
		r.run()
	}
}

// dropUnused deletes the kit imports a rewrite left unused (simnet, once
// simnet.ErrTimeout is os.ErrDeadlineExceeded).
func dropUnused(fset *token.FileSet, file *ast.File) {
	used := map[string]bool{}
	ast.Inspect(file, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok {
			if id, ok := sel.X.(*ast.Ident); ok {
				used[id.Name] = true
			}
		}
		return true
	})
	for _, im := range slices.Clone(file.Imports) {
		path, err := strconv.Unquote(im.Path.Value)
		if err != nil || !strings.HasPrefix(path, kit+"/") {
			continue
		}
		name := path[strings.LastIndex(path, "/")+1:]
		if im.Name != nil {
			name = im.Name.Name
		}
		if name == "_" || name == "." || used[name] {
			continue
		}
		if im.Name != nil {
			astutil.DeleteNamedImport(fset, file, im.Name.Name, path)
		} else {
			astutil.DeleteImport(fset, file, path)
		}
	}
}

// dstlint's renamed rules.
var ruleRenames = map[string]string{
	"current": "dst-current", "ctx-watcher": "context-watcher",
	"shared-primitive": "global-primitive", "mutable-global": "global-mutable",
}

var reOK = regexp.MustCompile(`^//dst:ok ([A-Za-z][\w-]*(?:, *[A-Za-z][\w-]*)*):`)

// okComment is a //dst:ok comment in v0.3.0's terms: renamed rules get
// their new names, and "//dst:ok Note: why", which excused every rule,
// is "//dst:ok: Note: why" (it would now read as a rule named Note).
func okComment(c string) string {
	m := reOK.FindStringSubmatchIndex(c)
	if m == nil {
		return c
	}
	list := c[m[2]:m[3]]
	if r := list[0]; r >= 'A' && r <= 'Z' {
		return "//dst:ok: " + c[m[2]:]
	}
	names := strings.Split(list, ",")
	for i, n := range names {
		t := strings.TrimSpace(n)
		if nn, ok := ruleRenames[t]; ok {
			names[i] = strings.Replace(n, t, nn, 1)
		}
	}
	return c[:m[2]] + strings.Join(names, ",") + c[m[3]:]
}
