// Package devtypes names a device value's types for race detection's
// filter ([race-device-package]): its own and those it wraps.
//
// Verified:
//   - [device-types-wrapped] Add names a value's type and every type it
//     wraps (its Unwrap chain, its embedded fields, an embedded
//     interface by the type it holds), a generic without its type
//     arguments, and nothing for an unnamed type.
package devtypes

import (
	"reflect"
	"strings"
)

// Add adds to seen the names ("package/path.Name": no pointer, no type
// arguments) of v's type and of every type it wraps: each layer of its
// Unwrap chain (any method Unwrap() with no arguments and one result,
// as dst.As follows dst.Unwrapper and Unwrap() FS or File), and the
// embedded fields of each (an embedded interface by the type it holds),
// recursively. It keeps no reference to v. An unnamed type adds no name.
func Add(seen map[string]bool, v any) {
	rv := reflect.ValueOf(v)
	for range 64 { // a cycle can't hang it
		if !rv.IsValid() {
			return
		}
		addType(seen, rv.Type(), rv, 0)
		m := rv.MethodByName("Unwrap")
		if !m.IsValid() || m.Type().NumIn() != 0 || m.Type().NumOut() != 1 || !rv.CanInterface() {
			return
		}
		out := m.Call(nil)[0]
		for out.IsValid() && out.Kind() == reflect.Interface {
			if out.IsNil() {
				return
			}
			out = out.Elem()
		}
		rv = out
	}
}

func addType(seen map[string]bool, t reflect.Type, v reflect.Value, depth int) {
	if depth > 16 {
		return
	}
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
		if v.IsValid() {
			if v.IsNil() {
				v = reflect.Value{}
			} else {
				v = v.Elem()
			}
		}
	}
	if name := Name(t); name != "" {
		if seen[name] && !v.IsValid() {
			return
		}
		seen[name] = true
	}
	if t.Kind() != reflect.Struct {
		return
	}
	for i := range t.NumField() {
		f := t.Field(i)
		if !f.Anonymous {
			continue
		}
		var fv reflect.Value
		if v.IsValid() {
			fv = v.Field(i)
		}
		if f.Type.Kind() == reflect.Interface {
			// What the field holds: its dynamic type.
			if fv.IsValid() && !fv.IsNil() {
				addType(seen, fv.Elem().Type(), fv.Elem(), depth+1)
			}
			continue
		}
		addType(seen, f.Type, fv, depth+1)
	}
}

// Name is a named type's "package/path.Name" without type arguments, ""
// for an unnamed or predeclared type.
func Name(t reflect.Type) string {
	if t.PkgPath() == "" || t.Name() == "" {
		return ""
	}
	n := t.Name()
	if i := strings.IndexByte(n, '['); i >= 0 {
		n = n[:i]
	}
	return t.PkgPath() + "." + n
}
