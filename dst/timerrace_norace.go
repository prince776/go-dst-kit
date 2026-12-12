//go:build !race

package dst

import "unsafe"

// timerRace and tickerRace: nothing without -race (timerrace_race.go),
// so a Timer and a Ticker are main's size.
type timerRace struct{}

type tickerRace struct{}

func raceArmToken() unsafe.Pointer { return nil }

func (r *timerRace) setName(n string)        {}
func (r *timerRace) nameOf() string          { return "" }
func (r *timerRace) setTok(p unsafe.Pointer) {}
func (r *timerRace) token() unsafe.Pointer   { return nil }

func (r *tickerRace) setTok(p unsafe.Pointer) {}
func (r *tickerRace) token() unsafe.Pointer   { return nil }
