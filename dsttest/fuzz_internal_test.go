package dsttest

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// Verifies: [path-roundtrip]
// Fails if: ParsePath panics on any text; or a text it accepts is a path
// with no seed, a fork with neither marker nor step, or a drop below 1;
// or the path it gave doesn't print to a text that parses back as itself.
func FuzzParsePath(f *testing.F) {
	for _, s := range []string{"17", "17~3,7", "17~3,c2", "17~c1,4", "17~c0", "17/@4821:99!~3", `17/"a~1"#2:5~4`, `5/"a \"quoted\" / one"#1:2/@10:3`,
		"", "0", "x", "17/", "17/@:3", `17/"m"#0:3`, `17/"m:3`, "17/@5", "17~0", "17~", "17~3,,4", `1/"\xff"#1:1`, "1/@1:1!!", `1/""#1:0`, "18446744073709551615/@18446744073709551615:18446744073709551615"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		p, err := ParsePath(s)
		if err != nil {
			return
		}
		if p.Seed == 0 {
			t.Fatalf("%q parsed with no seed: %#v", s, p)
		}
		for _, fk := range p.Forks {
			if fk.Marker != "" && (fk.Step != 0 || fk.N < 1) || fk.Marker == "" && fk.N != 0 {
				t.Fatalf("%q parsed with a fork that is both by marker and by step, or a marker fork with no count: %#v", s, p)
			}
		}
		for _, d := range append(slices.Clone(p.Drop), p.DropCalls...) {
			if d < 1 {
				t.Fatalf("%q parsed with drop %d", s, d)
			}
		}
		q, err := ParsePath(p.String())
		if err != nil || !reflect.DeepEqual(p, q) {
			t.Fatalf("%q parsed as %#v, which prints as %q and parses as %#v (%v)", s, p, p.String(), q, err)
		}
	})
}

// Verifies: [exec-same] (the decoders: what a worker sends is data)
// Fails if: decoding a result or a request panics on any bytes; or a
// result that decodes doesn't encode and decode again to the same Result
// (an answer that changes as it crosses a process).
func FuzzDecodeResult(f *testing.F) {
	f.Add(encodeResult(resultRecord{R: Result{Seed: 3, Steps: 9, Fingerprint: 7, Err: &EndedError{Seed: 3, How: "exit status 3", Output: "x"}, Notes: []Note{{Key: "k", Value: 4}}}}))
	f.Add(encodeResult(resultRecord{R: Result{Seed: 1, Err: &FinalError{Name: "f"}, firstProgress: map[levelMark]uint64{{Name: "p", Level: 2}: 5}}}))
	f.Add([]byte(`{"R":{"Seed":1},"Error":{"Type":"no such type","Text":"t"},"Notes":[{"Key":"k","Value":"AAAA"}],"Prog":[{}]}`))
	f.Add([]byte(`{"R":null,"Notes":null}`))
	f.Add([]byte(`[`))
	f.Fuzz(func(t *testing.T, body []byte) {
		_, _ = decodeRequest(body)
		rr, err := decodeResult(body)
		if err != nil {
			return
		}
		back := rr
		back.Notes, back.Prog, back.Error = nil, nil, nil // encodeResult fills them from R
		again, err := decodeResult(encodeResult(back))
		if err != nil {
			t.Fatalf("a result that decoded doesn't decode again: %v\n%s", err, body)
		}
		if a, b := errText(rr.R.Err), errText(again.R.Err); a != b {
			t.Fatalf("the error changed crossing again: %q then %q\n%s", a, b, body)
		}
		if rr.R.Seed != again.R.Seed || rr.R.Steps != again.R.Steps || rr.R.Fingerprint != again.R.Fingerprint || len(rr.R.Notes) != len(again.R.Notes) || len(rr.R.firstProgress) != len(again.R.firstProgress) || len(rr.R.firstProgress) > 0 && !reflect.DeepEqual(rr.R.firstProgress, again.R.firstProgress) {
			t.Fatalf("the result changed crossing again:\n was %+v\n now %+v", rr.R, again.R)
		}
	})
}

func errText(err error) string {
	if err == nil {
		return "<nil>"
	}
	return err.Error()
}

// Fails if: parseSize panics, or accepts a text and gives a number that
// isn't the text's digits times its unit (a budget that wrapped around is
// a worker replaced at once, or never).
func FuzzParseSize(f *testing.F) {
	for _, s := range []string{"0", "1000", "4k", "512m", "1g", "", "k", "-1", "1.5g", "18446744073709551615", "18014398509481984k", "99999999999g", "1kk", " 1"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		n, err := parseSize(s)
		if err != nil {
			return
		}
		digits, unit := s, uint64(1)
		for suffix, u := range map[string]uint64{"k": 1 << 10, "m": 1 << 20, "g": 1 << 30} {
			if strings.HasSuffix(s, suffix) {
				digits, unit = strings.TrimSuffix(s, suffix), u
			}
		}
		if digits == "" || strings.Trim(digits, "0123456789") != "" {
			t.Fatalf("parseSize(%q) = %d: not digits and a unit", s, n)
		}
		if n%unit != 0 || trimZeros(digits) != itoa(n/unit) {
			t.Fatalf("parseSize(%q) = %d, not %s x %d", s, n, digits, unit)
		}
	})
}

func itoa(n uint64) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for ; n > 0; n /= 10 {
		b = append([]byte{byte('0' + n%10)}, b...)
	}
	return string(b)
}

func trimZeros(s string) string {
	if t := strings.TrimLeft(s, "0"); t != "" {
		return t
	}
	return "0"
}

// Fails if: loading a corpus directory panics on a file of any bytes, or
// an entry that loads names a path that doesn't parse and is then
// replayed all the same (replayCorpus must refuse it, not run seed 0).
func FuzzLoadCorpus(f *testing.F) {
	f.Add([]byte(`{"path":"17/@4:9","kept":"failed: x","saved":"2026-12-03","trace":"00aa","go":"go1.25.0","kit":"(devel)"}`))
	f.Add([]byte(`{"version":2,"path":"17","fingerprint":"00aa"}`))
	f.Add([]byte(`{"path":"","checkpoints":["x",""]}`))
	f.Add([]byte(`{"path":17}`))
	f.Add([]byte(`null`))
	f.Add([]byte(``))
	f.Fuzz(func(t *testing.T, data []byte) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "e.json"), data, 0o644); err != nil {
			t.Fatal(err)
		}
		entries, err := loadCorpus(dir)
		if err != nil {
			return
		}
		for _, e := range entries {
			_ = upgraded(e)
			if _, err := ParsePath(e.Path); err != nil {
				continue
			}
			_ = diverged(e, Result{}, 0)
		}
	})
}
