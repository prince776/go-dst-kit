// Package snippets holds the site's Go samples as code that compiles:
// pages include them by region (<<< @/snippets/path.go#region), and CI
// vets this module and runs its tests, so a sample can't drift from the
// API. The tests of the packages in fails-by-design.txt fail on purpose
// (a page shows the bug they find): CI compiles them but never runs them.
package snippets
