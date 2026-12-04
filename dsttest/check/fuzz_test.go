package check

import (
	"bytes"
	"runtime"
	"strconv"
	"testing"
)

// Verifies: [values-identify-writes], [decode-is-bounded]
// Fails if: DecodeValue panics on any key and bytes; or accepts bytes
// that aren't exactly a value Value makes for that key and the id it
// returns; or refuses one Value made; or allocates far beyond the bytes
// it was given (a size field that claims gigabytes).
func FuzzDecodeValue(f *testing.F) {
	f.Add("k", Value("k", 7, 64), uint64(7), 64)
	f.Add("k", Value("k", 1, 0), uint64(1), 0)
	f.Add("k", []byte("k/1/99999999999/"), uint64(1), 3)
	f.Add("k", []byte("j/1/8/xx"), uint64(0), -5)
	f.Add("", []byte("/"), uint64(0), 1<<20)
	f.Add("\x01", []byte("\x01/0/-1/"), uint64(0), -1)
	f.Add("a/b", Value("a/b", 18446744073709551615, 40), uint64(2), 40)
	f.Fuzz(func(t *testing.T, key string, v []byte, id uint64, size int) {
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		got, err := DecodeValue(key, v)
		runtime.ReadMemStats(&after)
		if grew := after.TotalAlloc - before.TotalAlloc; grew > uint64(64*len(v)+len(key)+1<<16) {
			t.Fatalf("DecodeValue(%q, %d bytes) allocated %d bytes", key, len(v), grew)
		}
		if err == nil {
			// The size its header names, read here on its own.
			parts := bytes.SplitN(bytes.TrimPrefix(v, []byte(key+"/")), []byte("/"), 3)
			claimed, bad := 0, error(nil)
			if len(parts) == 3 {
				claimed, bad = strconv.Atoi(string(parts[1]))
			}
			// (A size below the header's own length, a negative one too,
			// is a value of the header alone: Value makes those.)
			if len(parts) != 3 || bad != nil || claimed > len(v) || !bytes.Equal(v, Value(key, got, claimed)) {
				t.Fatalf("DecodeValue(%q, %q) = %d, but that is no value Value makes (size field %d)", key, v, got, claimed)
			}
		}
		// And what Value makes decodes to its id (sizes kept small).
		size = min(max(size, 0), 1<<12)
		made := Value(key, id, size)
		if got, err := DecodeValue(key, made); err != nil || got != id {
			t.Fatalf("DecodeValue(%q, Value(%q, %d, %d)) = %d, %v", key, key, id, size, got, err)
		}
	})
}
