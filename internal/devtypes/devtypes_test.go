package devtypes

import (
	"io"
	"slices"
	"sort"
	"testing"
)

type inner struct{ n int }

type wrapsAny struct{ in any }

func (w *wrapsAny) Unwrap() any { return w.in }

type embedsIface struct {
	io.Reader
	x int
}

type embedsConcrete struct {
	*inner
}

type reader struct{}

func (reader) Read(p []byte) (int, error) { return 0, io.EOF }

type gen[T any] struct{ v T }

func names(v any) []string {
	seen := map[string]bool{}
	Add(seen, v)
	var out []string
	for n := range seen {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// Verifies: [device-types-wrapped]
// Fails if: a type v wraps (its Unwrap chain, an embedded concrete field,
// the dynamic type an embedded interface holds) is missing from its
// names, a generic's name keeps its type arguments, or an unnamed type
// adds a name.
func TestAdd(t *testing.T) {
	const p = "github.com/prince776/go-dst-kit/internal/devtypes."
	for _, c := range []struct {
		v    any
		want []string
	}{
		{&wrapsAny{in: &embedsIface{Reader: reader{}}}, []string{p + "embedsIface", p + "reader", p + "wrapsAny"}},
		{embedsConcrete{inner: &inner{}}, []string{p + "embedsConcrete", p + "inner"}},
		{&embedsConcrete{}, []string{p + "embedsConcrete", p + "inner"}},
		{&gen[int]{}, []string{p + "gen"}},
		{&wrapsAny{}, []string{p + "wrapsAny"}},
		{func() {}, nil},
	} {
		if got := names(c.v); !slices.Equal(got, c.want) {
			t.Errorf("%T: %v, want %v", c.v, got, c.want)
		}
	}
}
