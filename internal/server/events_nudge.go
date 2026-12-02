package server

import (
	"fmt"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// chainNudge tells a connection, through the "# ..." notice channel every
// client prints, which AGENTS.md on a repo's chain it has not read yet the
// first time it works in that repo. Clients connected before login printed
// AGENTS.md (or that never log in again) get the reminder all the same.
type chainNudge struct {
	mu   sync.Mutex
	read map[string]map[string]bool // session token -> AGENTS.md real paths read
	told map[string]bool            // connection token + repo root -> reminded
}

// addNudged queues a builder and, after it runs, checks the chains of its
// events plus extra (places an exec works in, not logged); notify queues a
// notice for the connection.
func (l *EventLog) addNudged(conn string, notify func(tok, msg string), fn func() []Event, extra func() []Event) {
	l.Add(func() []Event {
		out := fn()
		more := out
		if extra != nil {
			more = append(append([]Event{}, out...), extra()...)
		}
		l.nudge(conn, notify, more)
		return out
	})
}

func (l *EventLog) nudge(conn string, notify func(tok, msg string), evs []Event) {
	n := &l.chain
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.read == nil {
		n.read, n.told = map[string]map[string]bool{}, map[string]bool{}
		if l.dir != "" {
			// reads logged before a restart still count, so a restart does not nudge again
			n.markRead(ReadEvents(l.dir, time.Now().Add(-24*time.Hour)))
		}
	}
	n.markRead(evs)
	for _, e := range evs {
		if e.Repo == nil || e.Repo.Root == "" {
			continue
		}
		key := conn + "\x00" + e.Repo.Root
		if n.told[key] {
			continue
		}
		var miss []string
		for _, nd := range needs(e.Real, *e.Repo) {
			if !n.read[e.Tok][nd.Real] {
				miss = append(miss, nd.Real)
			}
		}
		if len(miss) == 0 {
			continue
		}
		n.told[key] = true
		name := e.Repo.Name
		if strings.Contains(e.Repo.Root, "/.hxoa/workers/") {
			name = e.WS // a worker checkout is named after its branch, not the repo
		}
		notify(conn, fmt.Sprintf("你在 %s 里动手了, 但还没读它链上的 AGENTS.md: %s。先按从外到内的顺序读完 (home 库里的用 hxoa -H cat), 再继续",
			name, strings.Join(miss, ", ")))
	}
}

// execPlaces are the directories and files an exec works in, for the chain
// check only: the exec dir, every cd and every path a reader command names.
func (l *EventLog) execPlaces(base Event, home string, o obsCtx) []Event {
	execDir := filepath.Join(base.Root, filepath.FromSlash(cleanRel(o.dir)))
	places := []string{execDir}
	for _, text := range []string{o.cmd, o.stdin} {
		dir := ""
		for _, seg := range shellSegments(text) {
			w := command(seg)
			if len(w) == 0 {
				continue
			}
			name := path.Base(w[0])
			if (name == "cd" || name == "pushd") && len(w) > 1 {
				dir = joinDir(dir, w[1])
				places = append(places, resolveShell(execDir, "", dir))
				continue
			}
			if !readerCmds[name] {
				continue
			}
			for _, a := range w[1:] {
				if !strings.HasPrefix(a, "-") && !strings.HasPrefix(a, redirMark) && strings.ContainsAny(a, "/.") {
					places = append(places, resolveShell(execDir, dir, a))
				}
			}
		}
	}
	lay := l.layout.get()
	rootReal := realPath(base.Root)
	var out []Event
	for _, p := range places {
		real := realPath(p)
		if isDir(real) {
			real = filepath.Join(real, "x") // repoOf and needs start from the parent of their argument
		}
		repo := lay.repoOf(real, rootReal, home)
		e := base
		e.Op, e.Real, e.Repo = "place", real, &repo
		out = append(out, e)
	}
	return out
}

// markRead records the AGENTS.md files each token has read; the caller holds mu.
func (n *chainNudge) markRead(evs []Event) {
	for _, e := range evs {
		if e.Op != "write" && filepath.Base(e.Real) == "AGENTS.md" {
			if n.read[e.Tok] == nil {
				n.read[e.Tok] = map[string]bool{}
			}
			n.read[e.Tok][e.Real] = true
		}
	}
}
