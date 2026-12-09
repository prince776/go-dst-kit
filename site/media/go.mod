// This directory is its own module only so that its media files stay out
// of the go-dst-kit module's download: the go command leaves any directory
// with a go.mod out of the enclosing module's zip. Nothing imports it.
module github.com/prince776/go-dst-kit/site/media

go 1.25.0
