// Package prometheus is a stub of the Prometheus client for the tests.
package prometheus

type Collector interface{}

type Registerer interface{ MustRegister(...Collector) }

var DefaultRegisterer Registerer

func MustRegister(cs ...Collector) {}

func NewRegistry() Registerer { return nil }
