package server

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Read-time analysis of the event log: sessions and the AGENTS.md chain
// check. Nothing here is stored; the console implements the same rules.

// SessionGap splits one token's events into sessions.
const SessionGap = 30 * time.Minute

// Session is one token's run of events without a gap over SessionGap.
type Session struct {
	ID         string            `json:"id"` // <token id>-<unix seconds of the first event>
	Tok        string            `json:"tok"`
	Label      string            `json:"label"`
	Start      time.Time         `json:"start"`
	End        time.Time         `json:"end"`
	Workspaces []string          `json:"workspaces"`
	Counts     map[string]int    `json:"counts"` // per op
	Chains     []Chain           `json:"chains"`
	Verdict    string            `json:"verdict"` // ok, missed, no_agents, read_only
	Repos      []string          `json:"repos"`
	Cells      map[string]string `json:"cells"`
	Skills     []SkillUse        `json:"skills"`
	Ckpts      []CkptAt          `json:"ckpts"`
	Verified   string            `json:"verified,omitempty"`
	Flow       *Flow             `json:"flow,omitempty"` // pstack stages, nil when none was touched
	Episodes   []Episode         `json:"episodes"`
	Active     bool              `json:"active"`           // last event within the online window
	Pstack     PstackLevel       `json:"pstack,omitempty"` // the connection's level now
	Fate       *ActFate          `json:"fate,omitempty"`   // removed by the owner or auto-cleared; see obsFate
	Events     []Event           `json:"events,omitempty"`
}

// Chain is the check for one repo a session wrote to.
type Chain struct {
	Repo       RepoRef      `json:"repo"`
	FirstWrite time.Time    `json:"first_write"`
	Path       string       `json:"path"`
	Layers     []LayerState `json:"layers"`
	OK         bool         `json:"ok"`
}

// LayerState is one required AGENTS.md: read, delivered (printed by login) or missed.
type LayerState struct {
	Layer string     `json:"layer"`
	Real  string     `json:"real"`
	State string     `json:"state"`
	At    *time.Time `json:"at,omitempty"`
}

// ReadEvents loads the daily files from since's date on; bad lines are skipped.
func ReadEvents(dir string, since time.Time) []Event {
	names, _ := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	sort.Strings(names)
	day := since.Format("2006-01-02")
	var out []Event
	for _, n := range names {
		if strings.TrimSuffix(filepath.Base(n), ".jsonl") < day {
			continue
		}
		f, err := os.Open(n)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 64<<10), 1<<20)
		for sc.Scan() {
			var e Event
			if json.Unmarshal(sc.Bytes(), &e) == nil && !e.TS.Before(since) {
				out = append(out, e)
			}
		}
		f.Close()
	}
	return out
}

// Sessionize groups events by token and splits on idle gaps; newest first.
func Sessionize(evs []Event, gap time.Duration) []Session {
	byTok := map[string][]Event{}
	for _, e := range evs {
		byTok[e.Tok] = append(byTok[e.Tok], e)
	}
	var out []Session
	for _, list := range byTok {
		sort.SliceStable(list, func(i, j int) bool { return list[i].TS.Before(list[j].TS) })
		start := 0
		for i := 1; i <= len(list); i++ {
			if i == len(list) || list[i].TS.Sub(list[i-1].TS) > gap {
				out = append(out, newSession(list[start:i]))
				start = i
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Start.After(out[j].Start) })
	return out
}

func newSession(evs []Event) Session {
	s := Session{Tok: evs[0].Tok, Label: evs[0].Label, Start: evs[0].TS, End: evs[len(evs)-1].TS,
		Counts: map[string]int{}, Events: evs}
	s.ID = s.Tok + "-" + itoa(int(s.Start.Unix()))
	seen := map[string]bool{}
	for _, e := range evs {
		s.Counts[e.Op]++
		if !seen[e.WS] {
			seen[e.WS] = true
			s.Workspaces = append(s.Workspaces, e.WS)
		}
	}
	s.Chains = Chains(evs)
	s.Verdict = verdict(evs, s.Chains)
	s.Repos = reposOf(evs)
	s.Cells = Coverage(evs, s.Chains)
	s.Skills = SkillsOf(evs)
	s.Ckpts = ckptsOf(evs)
	s.Verified = Verified(evs)
	var hits []flagHit
	s.Flow, hits = flowOf(evs)
	s.Episodes = Episodes(evs, s.Chains, hits)
	return s
}

func isRead(e *Event) bool { return e.Op == "read" || e.Op == "exec" }

// Chains checks, for each repo written to, that every AGENTS.md on the chain
// of the first write there was read or delivered before that write.
func Chains(evs []Event) []Chain {
	out := []Chain{}
	done := map[string]bool{}
	for i, e := range evs {
		if e.Op != "write" || e.Repo == nil || done[e.Repo.Root] {
			continue
		}
		done[e.Repo.Root] = true
		ch := Chain{Repo: *e.Repo, FirstWrite: e.TS, Path: e.Path, OK: true, Layers: []LayerState{}}
		for _, n := range e.Need {
			ls := LayerState{Layer: n.Layer, Real: n.Real, State: "missed"}
			for j := 0; j < i; j++ {
				r := &evs[j]
				if !isRead(r) || r.Real != n.Real {
					continue
				}
				at := r.TS
				ls.At = &at
				if r.Via == "login" {
					ls.State = "delivered"
				} else {
					ls.State = "read"
					break
				}
			}
			if ls.State == "missed" {
				ch.OK = false
			}
			ch.Layers = append(ch.Layers, ls)
		}
		out = append(out, ch)
	}
	return out
}

func verdict(evs []Event, chains []Chain) string {
	agents := false
	for i := range evs {
		if isRead(&evs[i]) && evs[i].Class != nil && evs[i].Class.Kind == "agents_md" {
			agents = true
			break
		}
	}
	if !agents {
		return "no_agents"
	}
	for _, c := range chains {
		if !c.OK {
			return "missed"
		}
	}
	if len(chains) == 0 {
		return "read_only"
	}
	return "ok"
}
