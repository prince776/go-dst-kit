// Package mixhook lets the kit's own runner (internal/injector) resolve a
// fault.Mix against a catalog without fault exporting the resolution: the
// Resolved type, Mix.Resolve and Mix.Groups stay unexported, and fault sets
// Resolve in its init function. The fault values travel as any, since this
// package can't import fault; the caller (the injector) knows the types.
package mixhook

// Resolved is a fault.Mix resolved against a catalog.
type Resolved struct {
	// On are the faults enabled, overrides applied ([]fault.Fault): the
	// catalog's in catalog order, then the test's own.
	On []any
	// Unmatched are patterns no catalog fault matched (they may still
	// name fault points).
	Unmatched []string
	// Problems are Sets and Caps that named no enabled fault, and Offs
	// that named no fault (nor a fault point the Mix enables).
	Problems []string
	// Groups are the Mix's own group rules ([]fault.FaultGroup).
	Groups []any
}

// Resolve resolves a fault.Mix (as any, to avoid an import cycle) against
// the catalog ([]fault.Fault, as []any), [mix-resolves]. fault sets it in
// its init function.
var Resolve func(mix any, catalog []any) Resolved
