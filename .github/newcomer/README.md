The install CI job copies `legacy` (a package for `dstmigrate` to rewrite)
into a fresh module that `go get`s go-dst-kit at the commit under test,
beside the quickstart's store and its failing first step, taken from
site/snippets/quickstart.
