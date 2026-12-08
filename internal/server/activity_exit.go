package server

import (
	"path"
	"slices"
)

// quietExits are the non-zero exits that answer a question rather than fail:
// no match, files differ, false. Exit 2 and up from these still fails.
var quietExits = map[string][]int{
	"grep": {1}, "egrep": {1}, "fgrep": {1}, "rg": {1},
	"diff": {1}, "cmp": {1},
	"test": {1}, "[": {1}, "[[": {1},
}

type execOutcome int

const (
	execOK    execOutcome = iota
	execQuiet             // non-zero but not a failure, see quietExits
	execFailed
)

// execResult judges an exit code by the line's last simple command, whose
// status bash returns: past cd ... &&, VAR=x and the stages of a pipe.
func execResult(cmd string, code int) execOutcome {
	if code == 0 {
		return execOK
	}
	segs := shellSegments(cmd)
	if len(segs) == 0 {
		return execFailed
	}
	if words := command(segs[len(segs)-1]); len(words) > 0 && slices.Contains(quietExits[path.Base(words[0])], code) {
		return execQuiet
	}
	return execFailed
}
