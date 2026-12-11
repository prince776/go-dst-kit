//go:build !race

package dst

// KitRead and KitWrite call read(p) and write(p) without -race: see
// kitio_race.go.
func KitRead(p []byte, read func([]byte) (int, error)) (int, error)   { return read(p) }
func KitWrite(p []byte, write func([]byte) (int, error)) (int, error) { return write(p) }
