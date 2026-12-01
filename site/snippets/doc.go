// Package snippets holds the site's Go samples as code that compiles:
// pages include them by region (<<< @/snippets/path.go#region), and CI
// vets this module and compiles its tests, so a sample can't drift from
// the API. Tests here are compiled in CI, not run: some show a bug on
// purpose (the quickstart's first steps).
package snippets
