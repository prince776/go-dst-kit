// Package hsm stands in for the custom-devices guide's HSM client.
package hsm

// Module is the HSM client's interface.
type Module interface {
	Open() (int, error)
	Sign(session int, msg string) (string, error)
}
