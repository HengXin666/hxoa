package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/HengXin666/hxoa/internal/proto"
)

// Observability log: which AGENTS.md, rules, skill and wiki files each
// connection read, what it wrote and committed, and the checkpoints it set.
// One JSON object per line in <data>/events/YYYY-MM-DD.jsonl (local date).
// Recording is best effort: events are built and written on one goroutine
// behind a bounded queue, a full queue drops the event, errors are ignored,
// so a request is never slowed down or failed by it.

// Event is one line of the log. Optional fields are omitted when empty.
type Event struct {
	TS      time.Time  `json:"ts"`
	Tok     string     `json:"tok"`             // token id, never the secret
	Label   string     `json:"label"`           // token label: "hark", "codex"
	Agent   string     `json:"agent,omitempty"` // sub-agent from X-Hxoa-Agent
	Sess    string     `json:"sess,omitempty"`  // login session from X-Hxoa-Session
	Link    string     `json:"link,omitempty"`  // paired home-repo token the request came through
	WS      string     `json:"ws"`              // workspace name
	Root    string     `json:"root"`            // workspace root (worktree in worker mode)
	Op      string     `json:"op"`              // connect, read, exec, write, commit, gate, ckpt
	Act     string     `json:"act,omitempty"`   // write: write, patch, rm, mv, mkdir
	Via     string     `json:"via,omitempty"`   // connect: login, hello; read: cat, login
	Path    string     `json:"path,omitempty"`  // relative to Root, or absolute when outside it
	Real    string     `json:"real,omitempty"`  // symlinks resolved; the key the chain check matches on
	Class   *Class     `json:"class,omitempty"` // what the file is
	Repo    *RepoRef   `json:"repo,omitempty"`  // repository the file or commit belongs to
	Need    []Need     `json:"need,omitempty"`  // write: AGENTS.md files on the chain that exist
	Cmd     string     `json:"cmd,omitempty"`   // exec / commit: redacted, truncated
	Code    *int       `json:"code,omitempty"`  // commit: exit code when it finished in the foreground
	MS      int64      `json:"ms,omitempty"`    // run from a container copy: how long it took
	Tail    string     `json:"tail,omitempty"`  // run from a container copy: last lines of output
	SHA     string     `json:"sha,omitempty"`   // commit: HEAD after a successful commit
	OK      *bool      `json:"ok,omitempty"`    // gate: checks passed
	Skipped bool       `json:"skipped,omitempty"`
	Failed  []string   `json:"failed,omitempty"`
	Ckpt    *Ckpt      `json:"ckpt,omitempty"`
	Stats   *StepStats `json:"stats,omitempty"` // ckpt: what the step it closed consumed
}

// Class says what a path is. Kind is agents_md, rules, skill, wiki or other.
type Class struct {
	Kind  string `json:"kind"`
	Layer string `json:"layer,omitempty"` // agents_md: home, area, repo, sub
	Skill string `json:"skill,omitempty"` // skill: folder name
	Role  string `json:"role,omitempty"`  // skill: skill_md, reference, script
	Scope string `json:"scope,omitempty"` // rules / skill: directory holding .agents (or .codex)
}

// RepoRef names a repository: Area/Name as in HX-Home (area "home" is the
// home repo itself, "ws" a repository HX-Home does not list).
type RepoRef struct {
	Area string `json:"area"`
	Name string `json:"name"`
	Root string `json:"root"`
	Home string `json:"home,omitempty"` // home repo whose layers apply
}

// Need is one AGENTS.md a write's chain requires.
type Need struct {
	Layer string `json:"layer"`
	Real  string `json:"real"`
}

// Ckpt mirrors the TSV columns of pstack show-me-your-work.
type Ckpt struct {
	Phase    string   `json:"phase"`
	Decision string   `json:"decision"`
	Why      string   `json:"why,omitempty"`
	Evidence string   `json:"evidence,omitempty"`
	Result   string   `json:"result,omitempty"`
	Steps    []string `json:"steps,omitempty"` // phase plan: the plan's steps
	Step     int      `json:"step,omitempty"`  // step N of the plan is done
	// structured plan: a revision (Plan or NoChange, with the user Input it
	// answers), a user input still waiting on one, or an item moving (Item, Status)
	Plan     *proto.PlanSpec `json:"plan,omitempty"`
	Input    string          `json:"input,omitempty"`
	Reason   string          `json:"reason,omitempty"`
	NoChange bool            `json:"nochange,omitempty"`
	Item     string          `json:"item,omitempty"`
	Status   string          `json:"status,omitempty"`
}

const (
	eventQueue = 1024
	cmdMax     = 300
)

// EventLog appends events to daily files. A nil *EventLog records nothing.
type EventLog struct {
	dir    string
	store  *Store
	ch     chan func() []Event
	layout layoutCache

	mu    sync.Mutex
	hello map[string]time.Time // token id -> last connect, to spot the AGENTS.md read login does
	chain chainNudge

	day  string
	f    *os.File
	taps []func(Event) // see every event written; only touched on the writer goroutine
}

func NewEventLog(dir string, store *Store) *EventLog {
	l := &EventLog{dir: dir, store: store, ch: make(chan func() []Event, eventQueue), hello: map[string]time.Time{}}
	l.layout.store = store
	go l.run()
	return l
}

// Dir is where the daily files go.
func (l *EventLog) Dir() string { return l.dir }

// Add queues a builder; it runs on the writer goroutine, so file system
// lookups in it never hold up the request.
func (l *EventLog) Add(fn func() []Event) {
	if l == nil {
		return
	}
	select {
	case l.ch <- fn:
	default:
	}
}

// addTap hands every event written from now on to fn as well. Listeners run
// in order on the writer goroutine, so each must return quickly.
func (l *EventLog) addTap(fn func(Event)) {
	l.ch <- func() []Event { l.taps = append(l.taps, fn); return nil }
}

// Flush waits until everything queued so far is written (tests, shutdown).
func (l *EventLog) Flush() {
	if l == nil {
		return
	}
	done := make(chan struct{})
	l.ch <- func() []Event { close(done); return nil }
	<-done
}

func (l *EventLog) run() {
	l.prune(time.Now())
	for fn := range l.ch {
		l.apply(fn)
	}
}

func (l *EventLog) apply(fn func() []Event) {
	defer func() { recover() }()
	for _, e := range fn() {
		l.write(e)
	}
}

func (l *EventLog) write(e Event) {
	if e.TS.IsZero() {
		e.TS = time.Now()
	}
	for _, tap := range l.taps {
		tap(e)
	}
	day := e.TS.Format("2006-01-02")
	if l.f == nil || day != l.day {
		if l.f != nil {
			l.f.Close()
			l.f = nil
		}
		if os.MkdirAll(l.dir, 0o700) != nil {
			return
		}
		f, err := os.OpenFile(filepath.Join(l.dir, day+".jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return
		}
		if l.day != "" {
			l.prune(e.TS)
		}
		l.f, l.day = f, day
	}
	b, err := json.Marshal(e)
	if err != nil {
		return
	}
	l.f.Write(append(b, '\n'))
}

func (l *EventLog) markHello(tok string, at time.Time) {
	l.mu.Lock()
	l.hello[tok] = at
	l.mu.Unlock()
}

// justConnected: the connection said hello a moment ago, so a root
// AGENTS.md read now is the one login prints (clients before 2.11 send no via).
func (l *EventLog) justConnected(tok string, at time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	h, ok := l.hello[tok]
	return ok && at.Sub(h) >= 0 && at.Sub(h) < 5*time.Second
}

var (
	secretRes = []*regexp.Regexp{
		regexp.MustCompile(`hx_[0-9a-f]{16,}`),
		regexp.MustCompile(`hxadm_[0-9A-Za-z_-]{8,}`),
		regexp.MustCompile(`gh[pousr]_[0-9A-Za-z]{20,}|github_pat_[0-9A-Za-z_]{20,}`),
		regexp.MustCompile(`sk-[0-9A-Za-z_-]{20,}`),
		regexp.MustCompile(`xox[abprs]-[0-9A-Za-z-]{10,}`),
		regexp.MustCompile(`AKIA[0-9A-Z]{16}`),
		regexp.MustCompile(`eyJ[0-9A-Za-z_-]{8,}\.[0-9A-Za-z_-]{8,}\.[0-9A-Za-z_-]{8,}`),
	}
	// key=value and header forms keep the key and lose the value.
	kvSecret = regexp.MustCompile(`(?i)((?:bearer|basic)\s+|(?:token|secret|password|passwd|pwd|api[_-]?key|access[_-]?key|auth)["']?\s*[=:]\s*["']?)[^\s"'&]{4,}`)
)

// redact masks anything that looks like a credential.
func redact(s string) string {
	for _, re := range secretRes {
		s = re.ReplaceAllString(s, "***")
	}
	return kvSecret.ReplaceAllString(s, "${1}***")
}

// clip redacts and cuts to n runes.
func clip(s string, n int) string {
	s = redact(s)
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n]) + "…"
}
