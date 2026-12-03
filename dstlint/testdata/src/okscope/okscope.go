//dst:simulated
package okscope

import (
	"sync"
	"time"

	"github.com/prince776/go-dst-kit/dst"
)

func trailing(mu *sync.Mutex) { //dst:ok a lock the caller owns
	go trailing(mu) // want `go statement escapes the World`
	x := 1          //dst:ok a trailing excuse reaches only its own line
	go func() {     // want `go statement escapes the World`
		_ = x
	}()
}

func alone() {
	//dst:ok a comment alone on its line excuses the next one
	time.Sleep(time.Second)
	time.Sleep(time.Second) // want `time.Sleep escapes the World`
}

func scoped(w *dst.World, start time.Time) {
	//dst:ok now-sub: a log line's age, not a timeout
	_ = w.Now().Sub(start)
	//dst:ok now-sub: the wrong rule for a sleep
	time.Sleep(time.Second) // want `time.Sleep escapes the World; use w.Sleep \[escape\]`
	//dst:ok escape,now-sub: both rules named
	_ = time.Now().Sub(w.Now())
}

func malformed() {
	time.Sleep(time.Second) //dst:ok // want `//dst:ok needs a reason` `time.Sleep escapes the World`
	time.Sleep(time.Second) //dst:ok escape: // want `//dst:ok needs a reason after the rule` `time.Sleep escapes the World`
	time.Sleep(time.Second) //dst:ok no-such-rule: a typo // want `//dst:ok names an unknown rule "no-such-rule"` `time.Sleep escapes the World`
	time.Sleep(time.Second) //dst:okay is not an excuse // want `time.Sleep escapes the World`
}

// A leading word and a colon reads as rules, whatever its case: neither
// form silently excuses every rule. //dst:ok: reads its reason as is.
func wordColon() {
	time.Sleep(time.Second) //dst:ok note: legacy // want `//dst:ok names an unknown rule "note".*write //dst:ok: why to excuse every rule` `time.Sleep escapes the World`
	time.Sleep(time.Second) //dst:ok Note: legacy // want `//dst:ok names an unknown rule "Note"` `time.Sleep escapes the World`
	time.Sleep(time.Second) //dst:ok TODO,later: legacy // want `//dst:ok names an unknown rule "TODO"` `time.Sleep escapes the World`
	time.Sleep(time.Second) //dst:ok current: renamed // want `//dst:ok names rule "current", renamed "dst-current"` `time.Sleep escapes the World`
	time.Sleep(time.Second) //dst:ok: Note: a legacy path no World reaches
	time.Sleep(time.Second) //dst:ok: // want `//dst:ok needs a reason` `time.Sleep escapes the World`
}
