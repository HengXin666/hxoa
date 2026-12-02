package server

import (
	"path/filepath"
	"strings"
	"time"
)

// Per-session summaries for the panel: rule coverage cells, skills used and checkpoints.

// Layers are the AGENTS.md levels a chain can hold, outermost first.
var Layers = []string{"home", "area", "repo", "sub"}

// SkillUse is one skill a session opened.
type SkillUse struct {
	Name    string      `json:"name"`
	Scope   string      `json:"scope"` // directory holding .agents (or .codex)
	SkillMD *time.Time  `json:"skill_md,omitempty"`
	Order   string      `json:"order"` // ok: SKILL.md first; late: a reference came first; none: SKILL.md never read
	Files   []SkillFile `json:"files"`
}

// SkillFile is one file of a skill, first read time.
type SkillFile struct {
	Path string    `json:"path"`
	Role string    `json:"role"`
	At   time.Time `json:"at"`
}

// CkptAt is a checkpoint with its time.
type CkptAt struct {
	Ckpt
	At time.Time `json:"at"`
	WS string    `json:"ws"`
}

func kindOf(e *Event) string {
	if e.Class == nil {
		return ""
	}
	return e.Class.Kind
}

// Coverage is one row of the matrix: each layer read, delivered, missed or none, plus rules.
func Coverage(evs []Event, chains []Chain) map[string]string {
	cells := map[string]string{}
	for _, layer := range Layers {
		state := "none"
		for i := range evs {
			e := &evs[i]
			if !isRead(e) || kindOf(e) != "agents_md" || e.Class.Layer != layer {
				continue
			}
			if e.Via != "login" {
				state = "read"
				break
			}
			state = "delivered"
		}
		for _, c := range chains {
			for _, l := range c.Layers {
				if l.Layer == layer && l.State == "missed" {
					state = "missed"
				}
			}
		}
		cells[layer] = state
	}
	var firstWrite, firstRules *time.Time
	for i := range evs {
		e := &evs[i]
		if e.Op == "write" && firstWrite == nil {
			firstWrite = &e.TS
		}
		if isRead(e) && kindOf(e) == "rules" && firstRules == nil {
			firstRules = &e.TS
		}
	}
	switch {
	case firstRules != nil && (firstWrite == nil || !firstRules.After(*firstWrite)):
		cells["rules"] = "read"
	case firstRules != nil:
		cells["rules"] = "late"
	case firstWrite != nil:
		cells["rules"] = "missed"
	default:
		cells["rules"] = "none"
	}
	return cells
}

// SkillsOf lists the skills read in a session, in first-read order.
func SkillsOf(evs []Event) []SkillUse {
	out := []SkillUse{}
	idx := map[string]int{}
	for i := range evs {
		e := &evs[i]
		if !isRead(e) || kindOf(e) != "skill" {
			continue
		}
		key := e.Class.Scope + "\x00" + e.Class.Skill
		k, ok := idx[key]
		if !ok {
			k = len(out)
			idx[key] = k
			out = append(out, SkillUse{Name: e.Class.Skill, Scope: e.Class.Scope, Files: []SkillFile{}})
		}
		s := &out[k]
		if e.Class.Role == "skill_md" && s.SkillMD == nil {
			at := e.TS
			s.SkillMD = &at
		}
		seen := false
		for _, f := range s.Files {
			seen = seen || f.Path == e.Path
		}
		if !seen {
			s.Files = append(s.Files, SkillFile{Path: e.Path, Role: e.Class.Role, At: e.TS})
		}
	}
	for k := range out {
		s := &out[k]
		s.Order = "ok"
		if s.SkillMD == nil {
			s.Order = "none"
			continue
		}
		for _, f := range s.Files {
			if f.Role != "skill_md" && f.At.Before(*s.SkillMD) {
				s.Order = "late"
			}
		}
	}
	return out
}

func ckptsOf(evs []Event) []CkptAt {
	out := []CkptAt{}
	for _, e := range evs {
		if e.Op == "ckpt" && e.Ckpt != nil {
			out = append(out, CkptAt{Ckpt: *e.Ckpt, At: e.TS, WS: e.WS})
		}
	}
	return out
}

// reposOf names the repos a session wrote to or committed in, as area/name.
func reposOf(evs []Event) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, e := range evs {
		if e.Repo == nil || (e.Op != "write" && e.Op != "commit") {
			continue
		}
		k := e.Repo.Area + "/" + e.Repo.Name
		if e.Repo.Name == "" {
			k = e.Repo.Area + "/" + filepath.Base(e.Repo.Root)
		}
		if !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	return out
}

// isVerify says a checkpoint records verification: its phase names verify or 验证.
func isVerify(c *Ckpt) bool {
	p := strings.ToLower(c.Phase)
	return strings.Contains(p, "verify") || strings.Contains(p, "验证")
}

// Verified is the record-only form of the rule "no commit without a verify
// checkpoint after the last write": ok, stale (written after the last verify),
// none (writes and no verify at all), or "" when the session wrote nothing.
func Verified(evs []Event) string {
	var lastWrite, lastVerify time.Time
	for _, e := range evs {
		switch {
		case e.Op == "write":
			lastWrite = e.TS
		case e.Op == "ckpt" && e.Ckpt != nil && isVerify(e.Ckpt):
			lastVerify = e.TS
		}
	}
	switch {
	case lastWrite.IsZero():
		return ""
	case lastVerify.IsZero():
		return "none"
	case lastVerify.Before(lastWrite):
		return "stale"
	}
	return "ok"
}
