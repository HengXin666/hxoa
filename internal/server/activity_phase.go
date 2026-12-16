package server

import (
	"regexp"
	"strings"
	"time"
)

// What each lane is doing, as phases worked out from signals hxoad already
// sees: reads, writes, the commands it runs and its checkpoints. Agents
// report nothing extra; a checkpoint's phase name only sharpens the guess.

type phaseKind string

const (
	phRead    phaseKind = "read"    // reading, planning, design
	phCode    phaseKind = "code"    // writing files
	phVerify  phaseKind = "verify"  // tests, builds, type checks
	phReview  phaseKind = "review"  // reviewing a diff or a PR
	phRework  phaseKind = "rework"  // writing again after a review or a push
	phShip    phaseKind = "ship"    // push, open a PR, wait on CI
	phMerge   phaseKind = "merge"   // landing on the main line
	phBlocked phaseKind = "blocked" // waiting on the owner, said by a checkpoint
)

const (
	actPhasesMax  = 60
	phaseWeakTurn = 2 * time.Minute // reads this long after a verify/review/ship signal start a read phase
)

// ActPhase is one run of a phase; End is its latest signal.
type ActPhase struct {
	Phase  phaseKind `json:"phase"`
	Start  time.Time `json:"start"`
	End    time.Time `json:"end"`
	N      int       `json:"n"`
	Fail   int       `json:"fail,omitempty"`
	Detail string    `json:"detail,omitempty"` // its latest command, file or checkpoint
	Hint   bool      `json:"hint,omitempty"`   // a checkpoint named it
	stats  *StepStats
}

// phaseSig is one signal. A weak one (a read, an unclassified command) only
// extends the phase it lands in, so reading while coding stays coding.
type phaseSig struct {
	kind   phaseKind
	strong bool
	detail string
	hint   bool
}

// lanePhases is a lane's phase history and its review loop counters.
type lanePhases struct {
	list      []ActPhase // oldest first
	reviews   int        // review phases begun
	reworks   int        // times it went back to writing after a review or a push
	sentBack  bool       // a review or push happened since it last wrote
	reworking bool       // writes count as rework until the next push or merge
}

func (p *lanePhases) cur() *ActPhase {
	if n := len(p.list); n > 0 {
		return &p.list[n-1]
	}
	return nil
}

func (p *lanePhases) begin(at time.Time, s phaseSig) {
	p.list = append(p.list, ActPhase{Phase: s.kind, Start: at, End: at, N: 1, Detail: s.detail, Hint: s.hint})
	if len(p.list) > actPhasesMax {
		p.list = append([]ActPhase(nil), p.list[len(p.list)-actPhasesMax:]...)
	}
}

func (c *ActPhase) extend(at time.Time, s phaseSig) {
	if at.After(c.End) {
		c.End = at
	}
	c.N++
	if s.detail != "" && (s.strong || c.Detail == "") {
		c.Detail = s.detail
	}
	c.Hint = c.Hint || s.hint
}

// see folds one signal in at time at.
func (p *lanePhases) see(at time.Time, s phaseSig) {
	c := p.cur()
	if s.kind == "" || (c != nil && at.Before(c.Start)) {
		return // nothing, or older than the phase it would land in
	}
	if !s.strong {
		switch {
		case c == nil:
			p.begin(at, phaseSig{kind: phRead, detail: s.detail})
		case c.Phase == phBlocked,
			c.Phase != phCode && c.Phase != phRework && c.Phase != phRead && at.Sub(c.End) >= phaseWeakTurn:
			p.begin(at, phaseSig{kind: phRead, detail: s.detail})
		default:
			c.extend(at, phaseSig{detail: s.detail})
		}
		return
	}
	in := func(k phaseKind) bool { return c != nil && c.Phase == k }
	switch s.kind {
	case phCode:
		if p.sentBack {
			s.kind = phRework
			p.reworks++
			p.sentBack, p.reworking = false, true
			p.begin(at, s)
			return
		}
		if p.reworking {
			s.kind = phRework
		}
	case phRework:
		if !in(phRework) || p.sentBack {
			p.reworks++
		}
		p.sentBack, p.reworking = false, true
	case phReview:
		if !in(phReview) {
			p.reviews++
		}
		p.sentBack = true
	case phShip:
		p.sentBack, p.reworking = true, false
	case phMerge:
		p.sentBack, p.reworking = false, false
	}
	if in(s.kind) {
		c.extend(at, s)
		return
	}
	p.begin(at, s)
}

// failed marks a failing command on the phase it ran in.
func (p *lanePhases) failed(kind phaseKind, at time.Time) {
	for i := len(p.list) - 1; i >= 0; i-- {
		c := &p.list[i]
		if c.Phase == kind || (kind == phCode && c.Phase == phRework) {
			c.Fail++
			if at.After(c.End) && i == len(p.list)-1 {
				c.End = at
			}
			return
		}
		if at.After(c.End) {
			return
		}
	}
}

// ended stretches the current phase to the end of a command that ran in it.
func (p *lanePhases) ended(kind phaseKind, at time.Time) {
	if c := p.cur(); c != nil && c.Phase == kind && at.After(c.End) {
		c.End = at
	}
}

var (
	mergeCmd   = regexp.MustCompile(`\bgh pr merge\b|\bhxoa merge\b|\bgit push\b.*[\s:+](main|master)(\s|$)`)
	shipRunCmd = regexp.MustCompile(`\bgit push\b|\bgh pr (create|checks|ready)\b|\bgh run (watch|view|rerun|list)\b|\bgh pr view\b.*(statusCheckRollup|checks)`)
	reviewCmd  = regexp.MustCompile(`\bgh pr (review|diff)\b|^\S*review\S*(\s|$)`)
)

// execSig classifies a command line by its strongest segment; unknown
// commands are weak reads.
func execSig(cmd string) phaseSig {
	rank := map[phaseKind]int{phVerify: 1, phReview: 2, phShip: 3, phMerge: 4}
	best := phaseSig{kind: phRead, detail: clip(cmd, 120)}
	for _, seg := range shellSegments(cmd) {
		line := strings.Join(command(seg), " ")
		var k phaseKind
		switch {
		case mergeCmd.MatchString(line):
			k = phMerge
		case shipRunCmd.MatchString(line):
			k = phShip
		case reviewCmd.MatchString(line):
			k = phReview
		case verifyCmd.MatchString(line):
			k = phVerify
		default:
			continue
		}
		if rank[k] > rank[best.kind] {
			best = phaseSig{kind: k, strong: true, detail: clip(line, 120)}
		}
	}
	return best
}

// ckptWords maps words in a checkpoint's phase name to a phase, first match wins.
var ckptWords = []struct {
	kind  phaseKind
	words []string
}{
	{phBlocked, []string{"block", "wait", "ask", "阻塞", "等"}},
	{phRework, []string{"rework", "fixup", "返工", "打回"}},
	{phReview, []string{"review", "audit", "审"}},
	{phMerge, []string{"merge", "land", "合并", "合入"}},
	{phShip, []string{"ship", "pr", "ci", "push", "release", "推送", "发布"}},
	{phVerify, []string{"verify", "test", "check", "验证", "测试"}},
	{phCode, []string{"code", "build", "impl", "fix", "编码", "实现"}},
	{phRead, []string{"mode", "plan", "design", "read", "issue", "investigate", "计划", "设计", "阅读", "调研"}},
}

// ckptSig: a checkpoint names its phase. `hxoa ckpt phase <name> ...` puts
// the name first in the decision. Names that match nothing are weak.
func ckptSig(c Ckpt) phaseSig {
	name, detail := strings.ToLower(strings.TrimSpace(c.Phase)), c.Decision
	if name == "phase" {
		f := strings.Fields(c.Decision)
		if len(f) == 0 {
			return phaseSig{}
		}
		name, detail = strings.ToLower(f[0]), strings.TrimSpace(strings.TrimPrefix(c.Decision, f[0]))
		if detail == "" {
			detail = f[0]
		}
	}
	detail = clip(detail, 120)
	if k := ckptKind(name); k != "" {
		return phaseSig{kind: k, strong: true, detail: detail, hint: true}
	}
	return phaseSig{kind: phRead, detail: detail}
}

// ckptKind matches whole words of a phase name: a short word must equal a
// word of the name, a longer one may start it, a CJK one may sit anywhere.
func ckptKind(name string) phaseKind {
	toks := strings.FieldsFunc(name, func(r rune) bool { return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9') })
	for _, w := range ckptWords {
		for _, x := range w.words {
			if x[0] >= 0x80 {
				if strings.Contains(name, x) {
					return w.kind
				}
				continue
			}
			for _, t := range toks {
				if t == x || (len(x) > 3 && strings.HasPrefix(t, x)) {
					return w.kind
				}
			}
		}
	}
	return ""
}
