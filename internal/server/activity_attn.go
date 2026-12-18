package server

import (
	"slices"
	"strings"
	"time"
)

// Why a lane needs the owner's eyes, shown on top of the activity panel.

type attnKind string

const (
	attnExecFailed attnKind = "exec_failed"  // its latest finished command failed
	attnGateFailed attnKind = "gate_failed"  // a commit was refused by .hxoa/checks.yml
	attnSkipCheck  attnKind = "skip_check"   // a commit went in with --skip-check
	attnDenied     attnKind = "denied"       // the pstack gate refused a request
	attnLongExec   attnKind = "long_exec"    // a command has been running a long time
	attnStalled    attnKind = "stalled"      // quiet with its plan unfinished
	attnCopyOff    attnKind = "copy_offline" // its container copy went quiet with unpushed edits
)

// copyOffline opens or closes the lane's copy_offline reason. It is a state,
// not a failure: it does not count toward the lane's failures.
func (a *activity) copyOffline(w actWho, at time.Time, text string, down bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	e := a.m[w.key()]
	if e == nil && !down {
		return
	}
	if e == nil {
		e = a.entry(w, at)
	}
	if !down {
		e.clear(attnCopyOff)
		return
	}
	if e.faults == nil {
		e.faults = map[attnKind]ActAttn{}
	}
	e.faults[attnCopyOff] = ActAttn{Kind: attnCopyOff, At: at, Text: text}
}

// ActAttn is one reason; At is when it began.
type ActAttn struct {
	Kind attnKind  `json:"kind"`
	At   time.Time `json:"at"`
	Text string    `json:"text"`
}

// Event-borne reasons are opened by fault and closed by clear when a later
// outcome resolves them: a passing command, a passing commit gate, a write
// that got through the pstack gate.

func (e *actEntry) fault(x ActAttn) {
	if e.faults == nil {
		e.faults = map[attnKind]ActAttn{}
	}
	e.faults[x.Kind] = x
	e.fails++
	e.lastErr = &x
}

func (e *actEntry) clear(kinds ...attnKind) {
	for _, k := range kinds {
		delete(e.faults, k)
	}
}

// gateOutcome turns a commit gate or pstack event from the log into reasons.
func (e *actEntry) gateOutcome(ev Event) {
	switch {
	case ev.Op == "gate" && ev.Skipped:
		e.fault(ActAttn{Kind: attnSkipCheck, At: ev.TS, Text: "git --skip-check"})
	case ev.Op == "gate" && ev.OK != nil && !*ev.OK:
		e.fault(ActAttn{Kind: attnGateFailed, At: ev.TS, Text: strings.Join(ev.Failed, ", ")})
	case ev.Op == "gate":
		e.clear(attnGateFailed, attnSkipCheck)
	case ev.Op == "pstack" && ev.Via == string(PstackEnforce):
		e.fault(ActAttn{Kind: attnDenied, At: ev.TS, Text: clip(pstackProblem(&ev), 160)})
	}
}

// attnStates derive reasons from the lane's state at now.
var attnStates = []func(e *actEntry, now time.Time) (ActAttn, bool){
	func(e *actEntry, now time.Time) (ActAttn, bool) {
		for _, x := range e.running {
			if now.Sub(x.since) > actLongExec {
				return ActAttn{Kind: attnLongExec, At: x.since, Text: x.target}, true
			}
		}
		return ActAttn{}, false
	},
	func(e *actEntry, now time.Time) (ActAttn, bool) {
		if e.plan == nil || e.plan.Done >= len(e.plan.Steps) || len(e.running) > 0 || now.Sub(e.last) < actStallAfter {
			return ActAttn{}, false
		}
		return ActAttn{Kind: attnStalled, At: e.last, Text: e.plan.Steps[e.plan.Done]}, true
	},
}

// attention lists the open reasons, oldest first.
func (e *actEntry) attention(now time.Time) []ActAttn {
	out := []ActAttn{}
	for _, x := range e.faults {
		out = append(out, x)
	}
	for _, f := range attnStates {
		if x, ok := f(e, now); ok {
			out = append(out, x)
		}
	}
	slices.SortFunc(out, func(x, y ActAttn) int {
		if c := x.At.Compare(y.At); c != 0 {
			return c
		}
		return strings.Compare(string(x.Kind), string(y.Kind))
	})
	return out
}
