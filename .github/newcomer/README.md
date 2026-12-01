The install CI job copies this into a fresh module that `go get`s
go-dst-kit at the commit under test: the quickstart's store and test
(`notes`), and a package for `dstmigrate` to rewrite (`legacy`).
