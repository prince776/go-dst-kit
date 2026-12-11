//go:build !race

package dst

// chanValueSent and chanValueReceived: nothing without -race
// (chanrace_race.go).
func chanValueSent[T any](v *T)     {}
func chanValueReceived[T any](v *T) {}
