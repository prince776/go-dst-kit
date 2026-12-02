module github.com/prince776/go-dst-kit/contrib

go 1.25.0

require (
	github.com/prince776/go-dst-kit v0.3.0
	golang.org/x/sync v0.12.0
	golang.org/x/time v0.12.0
)

// In-tree work builds against the root module beside it. RELEASING.md:
// contrib/v0.3.0 is tagged after the root's v0.3.0.
replace github.com/prince776/go-dst-kit => ../
