package fsmodel_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/fsmodel"
)

// modelled says which of the model's operations exercises each part of
// the file-system surface a World exposes: dst.FS's and dst.File's
// methods, and package dst's functions that take one.
var modelled = map[string][]fsmodel.Kind{
	"FS.OpenFile": {fsmodel.Open}, "FS.Mkdir": {fsmodel.Mkdir}, "FS.MkdirAll": {fsmodel.MkdirAll},
	"FS.Remove": {fsmodel.Remove}, "FS.RemoveAll": {fsmodel.RemoveAll}, "FS.Rename": {fsmodel.Rename},
	"FS.Stat": {fsmodel.Stat}, "FS.ReadDir": {fsmodel.ReadDir},
	"File.Read": {fsmodel.Read}, "File.Write": {fsmodel.Write}, "File.ReadAt": {fsmodel.ReadAt}, "File.WriteAt": {fsmodel.WriteAt},
	"File.Seek": {fsmodel.Seek}, "File.Close": {fsmodel.Close}, "File.Stat": {fsmodel.Fstat}, "File.Sync": {fsmodel.Sync},
	"File.Truncate": {fsmodel.Truncate},
	"Link":          {fsmodel.Link}, "Truncate": {fsmodel.TruncateName}, "Chmod": {fsmodel.Chmod}, "FileChmod": {fsmodel.FileChmod},
	"Fdatasync": {fsmodel.Fdatasync}, "Preallocate": {fsmodel.Preallocate}, "MmapRead": {fsmodel.MmapRead},
	"LockFile": {fsmodel.Lock, fsmodel.Unlock},
	"ReadFile": {fsmodel.Open, fsmodel.Read}, // and it reads every file of every final tree (Tree)
}

// notModelled is the rest of the surface, each with why the model leaves
// it out and what checks it instead. Every entry is a gap in the
// model's cover: nothing here is compared with the operating system on
// random sequences.
var notModelled = map[string]string{
	"File.Name":    "returns the name it was opened with; the contract suite's fs/name",
	"File.ReadDir": "a directory handle's position after the directory changes is the platform's own; the contract suite's fs/dirs reads one whole",
	"Readdir":      "as File.ReadDir",
	"Readdirnames": "as File.ReadDir",
	"Chtimes":      "times after other operations are the platform's and the clock's; the contract suite's fs/chmod-chtimes sets and reads them back",
	"SyncDir":      "durability only: nothing to see without a crash (the crash model's tests)",
	"FreeSpace":    "a number the operating system owns; simdisk's TestCapabilities",
	"MkdirTemp":    "random names; the contract suite's fs/temp",
	"CreateTemp":   "random names; the contract suite's fs/temp",
	"Create":       "OpenFile with O_RDWR|O_CREATE|O_TRUNC, which the model has",
	"Open":         "OpenFile with O_RDONLY, which the model has",
	"WriteFile":    "OpenFile, Write and Close, which the model has",
	"DirFS":        "a read-only view made of Open, Stat and ReadDir; the contract suite's fs/walk-glob",
	"Glob":         "made of ReadDir and Stat; the contract suite's fs/walk-glob",
	"Walk":         "made of ReadDir and Stat; the contract suite's fs/walk-glob",
	"WalkDir":      "made of ReadDir and Stat; the contract suite's fs/walk-glob",
}

// surface is the file-system surface a World exposes: the methods of
// dst.FS and dst.File, and package dst's exported functions whose first
// parameter is one (read from its source).
func surface(t *testing.T) []string {
	var out []string
	for name, typ := range map[string]reflect.Type{"FS": reflect.TypeFor[dst.FS](), "File": reflect.TypeFor[dst.File]()} {
		for i := range typ.NumMethod() {
			out = append(out, name+"."+typ.Method(i).Name)
		}
	}
	pkgs, err := parser.ParseDir(token.NewFileSet(), "../../dst", func(fi os.FileInfo) bool { return !strings.HasSuffix(fi.Name(), "_test.go") }, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, pkg := range pkgs {
		for _, file := range pkg.Files {
			for _, decl := range file.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok || fn.Recv != nil || !fn.Name.IsExported() || len(fn.Type.Params.List) == 0 {
					continue
				}
				if id, ok := fn.Type.Params.List[0].Type.(*ast.Ident); ok && (id.Name == "FS" || id.Name == "File") && !slices.Contains(out, fn.Name.Name) {
					out = append(out, fn.Name.Name)
				}
			}
		}
	}
	sort.Strings(out)
	return out
}

// Verifies: [model-covers-the-surface]
// Fails if: a method of dst.FS or dst.File, or a function of package dst
// that takes one, is neither exercised by an operation of the model nor
// listed with the reason it isn't (a new method the model silently
// doesn't cover); an entry of either list names nothing that exists, or
// an operation the model doesn't have; an operation of the model checks
// no part of the surface; or one of package os's open flags (O_RDONLY,
// O_WRONLY, O_RDWR, O_APPEND, O_CREATE, O_EXCL, O_SYNC, O_TRUNC) is in
// none of the generator's flag sets. That each operation is in fact
// generated, and succeeds and fails, is [model-is-the-os]'s test's.
func TestModelCoversTheSurface(t *testing.T) {
	names := surface(t)
	if len(names) < 30 {
		t.Fatalf("the surface has %d names: %v; the source wasn't read", len(names), names)
	}
	used := map[fsmodel.Kind]bool{}
	for _, name := range names {
		kinds, reason := modelled[name], notModelled[name]
		switch {
		case len(kinds) == 0 && reason == "":
			t.Errorf("%s is neither exercised by the model nor listed in notModelled with a reason", name)
		case len(kinds) > 0 && reason != "":
			t.Errorf("%s is in both lists", name)
		}
		for _, k := range kinds {
			used[k] = true
			if !slices.Contains(fsmodel.Kinds, k) {
				t.Errorf("%s names %q, which is no operation of the model", name, k)
			}
		}
	}
	for name := range modelled {
		if !slices.Contains(names, name) {
			t.Errorf("modelled lists %s, which the surface doesn't have", name)
		}
	}
	for name := range notModelled {
		if !slices.Contains(names, name) {
			t.Errorf("notModelled lists %s, which the surface doesn't have", name)
		}
	}
	for _, k := range fsmodel.Kinds {
		if !used[k] {
			t.Errorf("the model's operation %q checks no part of the surface", k)
		}
	}
	for name, flag := range map[string]int{"O_WRONLY": os.O_WRONLY, "O_RDWR": os.O_RDWR, "O_APPEND": os.O_APPEND,
		"O_CREATE": os.O_CREATE, "O_EXCL": os.O_EXCL, "O_SYNC": os.O_SYNC, "O_TRUNC": os.O_TRUNC} {
		if !slices.ContainsFunc(fsmodel.Flags, func(f int) bool { return f&flag == flag }) {
			t.Errorf("no generated Open has %s", name)
		}
	}
	if !slices.Contains(fsmodel.Flags, os.O_RDONLY) {
		t.Error("no generated Open is O_RDONLY alone")
	}
}
