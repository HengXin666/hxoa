package server

import (
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// One connection often does several things in a row. Episodes cut a session
// into tasks so each one shows its own steps, outcome and problems.

// EpisodeGap is the idle time that ends a task inside one session.
const EpisodeGap = 10 * time.Minute

// Episode is one task of a session: events [From, To) of Session.Events.
type Episode struct {
	From     int            `json:"from"`
	To       int            `json:"to"`
	Start    time.Time      `json:"start"`
	End      time.Time      `json:"end"`
	Title    string         `json:"title"`
	Playbook string         `json:"playbook,omitempty"`
	Repos    []string       `json:"repos"`
	Counts   map[string]int `json:"counts"`
	Steps    []FlowStep     `json:"steps"`
	Commits  []string       `json:"commits,omitempty"`
	Outcome  string         `json:"outcome"` // shipped, committed, verified, unverified, read_only
	Problems []Problem      `json:"problems"`
}

// Problem is one thing in a task worth a look.
type Problem struct {
	Kind   string    `json:"kind"` // fail, commit_fail, gate, conflict, reread, loop, missed, pstack, or a flow flag
	At     time.Time `json:"at"`
	Detail string    `json:"detail,omitempty"`
}

// Episode thresholds: the same file read this often with no write to it in
// between, or the same check run this often, is flagged.
const (
	rereadMax = 3
	loopMax   = 3
)

var commitMsg = regexp.MustCompile(`\bcommit\b[^\n]*?\s-[a-zA-Z]*m\s*(?:"([^"]+)"|'([^']+)')`)

// fileName keeps names with an extension; exec parsing can yield shell words.
var fileName = regexp.MustCompile(`^[\w@+-][\w.@+-]+\.\w+$`)

func commitMessage(cmd string) string {
	if m := commitMsg.FindStringSubmatch(cmd); m != nil {
		return m[1] + m[2]
	}
	return ""
}

// isWrite: a file write through hxoa, or an exec command that edits files.
func isWrite(e *Event) bool { return e.Op == "write" || (e.Op == "run" && e.Act == "build") }

// committedBy: a commit that went through, seen by the commit hook or in an exec.
func committedBy(e *Event) bool {
	ok := e.Code == nil || *e.Code == 0
	return ok && (e.Op == "commit" || (e.Op == "run" && e.Act == "commit"))
}

// topFiles names the most written files, for a title.
func topFiles(files map[string]int) string {
	var names []string
	for n := range files {
		names = append(names, n)
	}
	sort.Slice(names, func(i, j int) bool {
		return files[names[i]] > files[names[j]] || (files[names[i]] == files[names[j]] && names[i] < names[j])
	})
	if len(names) == 0 {
		return ""
	}
	more := ""
	if len(names) > 3 {
		more = fmt.Sprintf(" 等 %d 个文件", len(names))
		names = names[:3]
	}
	return "改 " + strings.Join(names, ", ") + more
}

// Episodes segments a session's time-sorted events. A task ends at an idle gap
// over EpisodeGap, a login or pstack entry read after it wrote, or a write
// after it committed. Chains and flags are the session's, attributed to the
// task they happened in.
func Episodes(evs []Event, chains []Chain, flags []flagHit) []Episode {
	out := []Episode{}
	from := 0
	wrote, committed := false, false
	for i := 0; i <= len(evs); i++ {
		if i < len(evs) && i > from {
			e := &evs[i]
			st, _ := stageOf(e)
			cut := cutsTask(e.TS.Sub(evs[i-1].TS), st == "entry" || (e.Op == "connect" && e.Via == "login"), isWrite(e), wrote, committed)
			if !cut {
				wrote = wrote || isWrite(e)
				committed = committed || committedBy(e)
				continue
			}
		}
		if i > from {
			out = append(out, newEpisode(evs, from, i, chains, flags))
		}
		if i < len(evs) {
			wrote, committed = isWrite(&evs[i]), committedBy(&evs[i])
		}
		from = i
	}
	return out
}

func newEpisode(all []Event, from, to int, chains []Chain, flags []flagHit) Episode {
	evs := all[from:to]
	ep := Episode{From: from, To: to, Start: evs[0].TS, End: evs[len(evs)-1].TS, Repos: reposOf(evs),
		Counts: map[string]int{}, Steps: []FlowStep{}, Problems: []Problem{}}
	if f := FlowOf(evs); f != nil {
		ep.Steps = f.Steps
	}
	var lastCkpt, msg string
	shipped, committed := false, false
	reads := map[string]int{}
	runs := map[string]int{}
	files := map[string]int{}
	add := func(kind string, at time.Time, detail string) {
		if n := len(ep.Problems); n > 0 && ep.Problems[n-1].Kind == kind && ep.Problems[n-1].At.Equal(at) {
			return // the commit hook and the exec both saw it
		}
		ep.Problems = append(ep.Problems, Problem{Kind: kind, At: at, Detail: detail})
	}
	for i := range evs {
		e := &evs[i]
		ep.Counts[e.Op]++
		failed := e.Code != nil && *e.Code != 0
		if isWrite(e) {
			clear(runs)
		}
		switch e.Op {
		case "read":
			if e.Via == "login" || e.Real == "" {
				break
			}
			reads[e.Real]++
			if reads[e.Real] == rereadMax {
				add("reread", e.TS, fmt.Sprintf("%s 读了 %d 次, 中间没改过", e.Path, rereadMax))
			}
		case "write":
			delete(reads, e.Real)
			if b := filepath.Base(e.Path); fileName.MatchString(b) {
				files[b]++
			}
		case "run":
			switch {
			case failed && e.Act == "commit":
				add("commit_fail", e.TS, fmt.Sprintf("退出码 %d: %s", *e.Code, clip(e.Cmd, 100)))
			case failed:
				add("fail", e.TS, fmt.Sprintf("退出码 %d: %s", *e.Code, clip(e.Cmd, 100)))
			case e.Act == "verify":
				runs[e.Cmd]++
				if runs[e.Cmd] == loopMax {
					add("loop", e.TS, fmt.Sprintf("没改代码, 同一条检查跑了 %d 次: %s", loopMax, clip(e.Cmd, 80)))
				}
			}
			shipped = shipped || (e.Act == "ship" && !failed)
			if committedBy(e) {
				committed = true
				msg = firstOf(commitMessage(e.Cmd), msg)
			}
		case "commit":
			if failed {
				add("commit_fail", e.TS, fmt.Sprintf("退出码 %d", *e.Code))
				break
			}
			committed = true
			if e.SHA != "" {
				ep.Commits = append(ep.Commits, e.SHA[:min(7, len(e.SHA))])
			}
			msg = firstOf(commitMessage(e.Cmd), msg)
		case "gate":
			if e.OK != nil && !*e.OK {
				add("gate", e.TS, "提交检查未过: "+strings.Join(e.Failed, ", "))
			}
		case "conflict":
			add("conflict", e.TS, e.Path)
		case "pstack":
			add("pstack", e.TS, pstackProblem(e))
		case "ckpt":
			if e.Ckpt != nil {
				lastCkpt = e.Ckpt.Decision
			}
		}
		if st, d := stageOf(e); st == "playbook" && ep.Playbook == "" {
			ep.Playbook = d
		}
	}
	for _, c := range chains {
		if !c.OK && !c.FirstWrite.Before(ep.Start) && !c.FirstWrite.After(ep.End) {
			var miss []string
			for _, l := range c.Layers {
				if l.State == "missed" {
					miss = append(miss, l.Layer)
				}
			}
			add("missed", c.FirstWrite, fmt.Sprintf("%s 写之前没读 AGENTS.md: %s", c.Repo.Name, strings.Join(miss, ", ")))
		}
	}
	for _, f := range flags {
		if f.Flag != "unverified_end" && !f.At.Before(ep.Start) && !f.At.After(ep.End) {
			add(f.Flag, f.At, "")
		}
	}
	ep.Outcome = outcomeOf(evs, committed, shipped)
	ep.Title = firstOf(msg, lastCkpt, topFiles(files), ep.Playbook)
	if ep.Title == "" {
		ep.Title = "浏览 " + strings.Join(wsOf(evs), ", ")
		switch {
		case ep.Outcome != "read_only":
			ep.Title = "在 " + strings.Join(wsOf(evs), ", ") + " 里用命令改动"
		case ep.Counts["run"] > 0:
			ep.Title = "在 " + strings.Join(wsOf(evs), ", ") + " 里跑命令"
		}
	}

	return ep
}

// outcomeOf: shipped or committed when it did, otherwise whether the last write
// was followed by a passing check.
func outcomeOf(evs []Event, committed, shipped bool) string {
	switch {
	case shipped:
		return "shipped"
	case committed:
		return "committed"
	}
	dirty, wrote := false, false
	for i := range evs {
		e := &evs[i]
		switch {
		case isWrite(e):
			dirty, wrote = true, true
		case e.Op == "run" && e.Act == "verify" && (e.Code == nil || *e.Code == 0):
			dirty = false
		case e.Op == "ckpt" && e.Ckpt != nil && isVerify(e.Ckpt):
			dirty = false
		}
	}
	switch {
	case !wrote:
		return "read_only"
	case dirty:
		return "unverified"
	}
	return "verified"
}

func firstOf(list ...string) string {
	for _, s := range list {
		if s = strings.TrimSpace(s); s != "" {
			return clip(s, 120)
		}
	}
	return ""
}

func wsOf(evs []Event) []string {
	var out []string
	for _, e := range evs {
		name := e.WS
		if name == "" {
			name = filepath.Base(e.Root)
		}
		if !hasStr(out, name) {
			out = append(out, name)
		}
	}
	return out
}
