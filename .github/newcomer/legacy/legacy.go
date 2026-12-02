// Package legacy is code before migration: dstmigrate rewrites it.
package legacy

import (
	"time"

	"github.com/prince776/go-dst-kit/dst"
)

type Server struct{ w *dst.World }

func (s *Server) Tick() { time.Sleep(time.Millisecond) }
