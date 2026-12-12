//go:build race

package dst

import (
	"unsafe"

	"github.com/prince776/go-dst-kit/internal/sched"
)

// timerRace and tickerRace are a timer's and a ticker's race detection
// state: the current arming's token and (AfterFunc) the callback's
// goroutine name. Without -race they are empty, and the structs main's
// size.
type timerRace struct {
	name string
	tok  unsafe.Pointer
}

type tickerRace struct{ tok unsafe.Pointer }

// raceArmToken is a fresh token for one arming, released by the arming
// goroutine: Go's resetTimer release, on this arming alone.
func raceArmToken() unsafe.Pointer {
	tok := unsafe.Pointer(new(byte))
	sched.RaceRelease(tok)
	return tok
}

func (r *timerRace) setName(n string)        { r.name = n }
func (r *timerRace) nameOf() string          { return r.name }
func (r *timerRace) setTok(p unsafe.Pointer) { r.tok = p }
func (r *timerRace) token() unsafe.Pointer   { return r.tok }

func (r *tickerRace) setTok(p unsafe.Pointer) { r.tok = p }
func (r *tickerRace) token() unsafe.Pointer   { return r.tok }
