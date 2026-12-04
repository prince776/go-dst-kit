module github.com/prince776/go-dst-kit/integration/x

go 1.25.0

require (
	github.com/prince776/go-dst-kit v0.0.0
	golang.org/x/sync v0.12.0
	golang.org/x/time v0.12.0
)

// In-tree work builds against the root module it sits in; v0.0.0 is a
// placeholder until a release sets it (RELEASING.md).
replace github.com/prince776/go-dst-kit => ../../
