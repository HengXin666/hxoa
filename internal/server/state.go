package server

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// Workspace is one local directory the user shares.
type Workspace struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Path    string `json:"path"`
	Workers bool   `json:"workers"` // each token works in its own git worktree
	Exec    bool   `json:"exec"`    // allow command execution
	// NoAttach turns off hxoa gh attach for every connection here. It is on
	// by default, whatever the token: only the owner opts out, in the panel.
	NoAttach bool `json:"no_attach,omitempty"`
	// NoCopyHint drops the container copy section (prompts/copy.md) from the
	// connection prompt, for repos whose code must stay on this machine. The
	// section is shown by default; only the owner turns it off.
	NoCopyHint bool `json:"no_copy_hint,omitempty"`
	// Strict is strict mode for connections logged in here (strict.go):
	// masking leaves no trace in replies and exec is cut down to git / gh in
	// a sandbox. Only the owner sets it, in the panel.
	Strict bool `json:"strict,omitempty"`
	// Home is the id of another workspace paired as this one's home repo:
	// shared context (architecture, contracts, ADRs) every session of this
	// workspace also reads and writes. Each token here then gets a token of
	// the same name there, and the connection prompt carries both logins.
	Home string `json:"home,omitempty"`
	// HomeLib marks a workspace registered as a home repo. Only these can
	// be picked as another workspace's Home; they are listed apart from the
	// project workspaces in the panel and never have a home repo themselves.
	HomeLib bool        `json:"home_lib,omitempty"`
	Pstack  PstackLevel `json:"pstack,omitempty"` // default for its connections; "" is automatic
	Created time.Time   `json:"created"`
	// Remotes are the root's git remotes, origin first, read by hxoad on
	// connect and plan (see remotes.go); RemotesAt is when they were read.
	Remotes   []Remote  `json:"remotes,omitempty"`
	RemotesAt time.Time `json:"remotes_at,omitempty"`
	// Temp marks a workspace an agent or a program registered for itself
	// (recycle.go). Only these are ever unregistered by recycling; a
	// workspace the user added in the panel never is. Files are never touched.
	Temp bool `json:"temp,omitempty"`
	// NoMap keeps this workspace off the hub: never offered as a placeholder,
	// never synced because the hub asks (docs/SYNC.md 占位与懒同步)
	NoMap bool `json:"no_map,omitempty"`
	// Mirror marks a workspace made from a client's placeholder; its files
	// arrive the first time it is used (mirror.go)
	Mirror *Mirror `json:"mirror,omitempty"`
}

// Token is one connection identity. Deleting it cuts that agent off at once and
// drops it from the connection count.
type Token struct {
	ID        string      `json:"id"`
	Secret    string      `json:"secret"`
	Workspace string      `json:"workspace"`
	Label     string      `json:"label"` // who the user says this is: "hark", "claude-local"
	Created   time.Time   `json:"created"`
	LastSeen  time.Time   `json:"last_seen,omitempty"`
	LastIP    string      `json:"last_ip,omitempty"`
	Ops       int64       `json:"ops"`
	Bye       bool        `json:"bye,omitempty"`    // client logged out; next request revives it
	Check     *CheckState `json:"check,omitempty"`  // last commit gate
	Home      string      `json:"home,omitempty"`   // paired token in the workspace's home repo
	Auto      bool        `json:"auto,omitempty"`   // created by pairing; goes when no token points at it
	Pstack    PstackLevel `json:"pstack,omitempty"` // override of the workspace level; "" inherits
	// Paths narrows the connection to these workspace-relative prefixes
	// (empty is the whole workspace); exec is off while it is set.
	Paths []string `json:"paths,omitempty"`
	RO    bool     `json:"ro,omitempty"` // read only: no writes, exec or merge
	// Temp marks a connection an agent dispatch minted (AIOA mappings and
	// the like), as opposed to one the user made in the panel: it folds away
	// in lists and is recycled after the handoff period (recycle.go). Paired
	// Auto tokens count as temp too. Keep exempts a temp one from recycling.
	Temp bool `json:"temp,omitempty"`
	Keep bool `json:"keep,omitempty"`
}

// UpdateConfig is how the panel updates hxoad. SourceDir, when set, is the
// git checkout hxoad is built from (see update_source.go).
type UpdateConfig struct {
	SourceDir string `json:"source_dir,omitempty"`
}

type stateFile struct {
	Workspaces []*Workspace  `json:"workspaces"`
	Tokens     []*Token      `json:"tokens"`
	Tunnel     *TunnelConfig `json:"tunnel,omitempty"`
	Admins     []*AdminToken `json:"admin_tokens,omitempty"`
	Update     *UpdateConfig `json:"update,omitempty"`
	Observe    *Baseline     `json:"observe,omitempty"`
	Push       *PushConfig   `json:"push,omitempty"`
	Monitor    *MonitorState `json:"monitor,omitempty"`
	// PstackTasks keeps each session's chosen mode across restarts
	PstackTasks map[string]PstackTaskState `json:"pstack_tasks,omitempty"`
	// Mask is the global ordered desensitization rule list (mask.go), applied to
	// every workspace
	Mask []MaskRule `json:"mask,omitempty"`
	// Masks is the per-workspace shape older versions wrote; read once and
	// folded into Mask, never written
	Masks map[string][]MaskRule `json:"masks,omitempty"`
	// StrictUntil is when the panel's temporary global strict switch ends
	StrictUntil *time.Time `json:"strict_until,omitempty"`
	// Recycle tunes how temp connections are reclaimed (recycle.go)
	Recycle *RecycleConfig `json:"recycle,omitempty"`
	// MaskGit is the commit id key (hex) of each workspace whose remote is
	// hidden, by workspace id (mask_git.go)
	MaskGit map[string]string `json:"mask_git,omitempty"`
}

// Store keeps state in memory and persists it to one JSON file.
type Store struct {
	mu        sync.RWMutex
	path      string
	ws        map[string]*Workspace
	tokens    map[string]*Token // by secret
	tunnel    TunnelConfig
	admins    map[string]*AdminToken // by secret hash
	update    UpdateConfig
	baseline  Baseline
	push      PushConfig
	monitor   MonitorState
	tasks     map[string]PstackTaskState
	byeSess   map[string]bool // tok|sess logged out, in memory only
	mask      []MaskRule      // global, ordered
	maskSet   *maskSet
	maskErr   error
	gitKeys   map[string]string // workspace id -> commit id key (hex), mask_git.go
	strictTo  time.Time         // end of the temporary global strict switch; zero when off
	recycle   RecycleConfig
	dirty     bool
	OnlineFor time.Duration
}

func OpenStore(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	s := &Store{
		path:      filepath.Join(dir, "state.json"),
		ws:        map[string]*Workspace{},
		tokens:    map[string]*Token{},
		admins:    map[string]*AdminToken{},
		OnlineFor: 3 * time.Minute,
	}
	raw, err := os.ReadFile(s.path)
	if err == nil {
		var f stateFile
		if err := json.Unmarshal(raw, &f); err != nil {
			return nil, err
		}
		for _, w := range f.Workspaces {
			s.ws[w.ID] = w
		}
		for _, t := range f.Tokens {
			s.tokens[t.Secret] = t
		}
		if f.Tunnel != nil {
			s.tunnel = *f.Tunnel
		}
		for _, a := range f.Admins {
			s.admins[a.Hash] = a
		}
		if f.Update != nil {
			s.update = *f.Update
		}
		if f.Observe != nil {
			s.baseline = *f.Observe
		}
		if f.Push != nil {
			s.push = *f.Push
		}
		if f.Monitor != nil {
			s.monitor = *f.Monitor
		}
		if f.Recycle != nil {
			s.recycle = *f.Recycle
		}
		s.tasks = f.PstackTasks
		s.gitKeys = f.MaskGit
		if f.StrictUntil != nil {
			s.strictTo = *f.StrictUntil
		}
		migrated := s.loadMasksLocked(f.Mask, f.Masks)
		if s.migrateHomeLibsLocked() || migrated {
			if err := s.saveLocked(); err != nil {
				return nil, err
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	go s.flushLoop()
	return s, nil
}

// migrateHomeLibsLocked registers, for state written before 2.10.0, every
// workspace some project already uses as its home repo as a home library.
// It reports whether anything changed.
func (s *Store) migrateHomeLibsLocked() bool {
	changed := false
	for _, w := range s.ws {
		if h := s.ws[w.Home]; w.Home != "" && h != nil && !h.HomeLib {
			h.HomeLib = true
			changed = true
		}
	}
	return changed
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

var labelRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,31}$`)

// Auth resolves a bearer secret and records the visit.
func (s *Store) Auth(secret, ip string) (*Token, *Workspace) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.tokens[secret]
	if t == nil {
		return nil, nil
	}
	w := s.ws[t.Workspace]
	if w == nil {
		return nil, nil
	}
	t.LastSeen = time.Now()
	t.LastIP = ip
	t.Ops++
	t.Bye = false
	s.dirty = true
	cw, ct := *w, *t
	return &ct, &cw
}

func (s *Store) Bye(secret string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if t := s.tokens[secret]; t != nil {
		t.Bye = true
		s.dirty = true
	}
}

func (s *Store) Online(t *Token) bool {
	return !t.Bye && !t.LastSeen.IsZero() && time.Since(t.LastSeen) < s.OnlineFor
}

func (s *Store) AddWorkspace(name, path string, workers, exec bool) (*Workspace, error) {
	return s.AddWorkspaceKind(name, path, workers, exec, false)
}

// AddWorkspaceKind adds a workspace; homeLib registers it as a home library.
func (s *Store) AddWorkspaceKind(name, path string, workers, exec, homeLib bool) (*Workspace, error) {
	abs, err := s.workspaceDir(path)
	if err != nil {
		return nil, err
	}
	if name == "" {
		name = filepath.Base(abs)
	}
	if workers && !isGitRepo(abs) {
		return nil, errors.New("workers 需要工作区是 git 仓库")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if n := s.takenLocked(abs, ""); n != "" {
		return nil, errors.New("这个目录已经是工作区: " + n)
	}
	w := &Workspace{ID: randHex(4), Name: name, Path: abs, Workers: workers, Exec: exec, HomeLib: homeLib, Created: time.Now()}
	s.ws[w.ID] = w
	s.dirty = true
	s.saveLocked()
	return w, nil
}

// WorkspacePatch is a partial update; nil fields stay as they are.
type WorkspacePatch struct {
	Name     *string
	Workers  *bool
	Exec     *bool
	Attach   *bool   // gh attach; false opts out
	CopyHint *bool   // container copy section in the prompt; false drops it
	Home     *string // "" unpairs
	HomeLib  *bool   // register as / turn back from a home library
	Pstack   *PstackLevel
	Path     *string // new root, an existing directory
	Map      *bool   // offered to the hub; false sets NoMap
	Strict   *bool   // strict mode (strict.go); the panel only
}

func (s *Store) UpdateWorkspace(id string, name *string, workers, exec *bool, home *string) (*Workspace, error) {
	return s.PatchWorkspace(id, WorkspacePatch{Name: name, Workers: workers, Exec: exec, Home: home})
}

func (s *Store) PatchWorkspace(id string, p WorkspacePatch) (*Workspace, error) {
	name, workers, exec, home := p.Name, p.Workers, p.Exec, p.Home
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.ws[id]
	if w == nil {
		return nil, errors.New("工作区不存在")
	}
	root, err := s.rootLocked(w, p.Path)
	if err != nil {
		return nil, err
	}
	lib := w.HomeLib
	if p.HomeLib != nil {
		lib = *p.HomeLib
	}
	curHome := w.Home
	if home != nil {
		curHome = *home
	}
	if lib && curHome != "" {
		if w.HomeLib {
			return nil, errors.New(w.Name + " 是 home 库, 不能再关联别的 home 库")
		}
		return nil, errors.New(w.Name + " 关联了 home 库, 先取消关联再登记成 home 库")
	}
	if !lib && w.HomeLib {
		var users []string
		for _, o := range s.ws {
			if o.Home == id {
				users = append(users, o.Name)
			}
		}
		if len(users) > 0 {
			sort.Strings(users)
			return nil, errors.New(strings.Join(users, ", ") + " 还关联着 " + w.Name + ", 先取消关联再改回普通工作区")
		}
	}
	if home != nil && *home != "" && *home != w.Home {
		h := s.ws[*home]
		switch {
		case h == nil:
			return nil, errors.New("要关联的 home 库不存在")
		case h.ID == id:
			return nil, errors.New("不能把工作区自己设成 home 库")
		case !h.HomeLib:
			return nil, errors.New(h.Name + " 还不是 home 库, 先在左侧「home 库」里登记它")
		case h.Home != "":
			return nil, errors.New(h.Name + " 自己关联了 home 库, 不能再当别人的 home 库")
		}
	}
	if (workers != nil && *workers || workers == nil && w.Workers && root != w.Path) && !isGitRepo(root) {
		return nil, errors.New("workers 需要工作区是 git 仓库")
	}
	w.Path = root
	if name != nil && *name != "" {
		w.Name = *name
	}
	if workers != nil {
		w.Workers = *workers
	}
	if exec != nil {
		w.Exec = *exec
	}
	if p.Attach != nil {
		w.NoAttach = !*p.Attach
	}
	if p.CopyHint != nil {
		w.NoCopyHint = !*p.CopyHint
	}
	if p.Map != nil {
		w.NoMap = !*p.Map
	}
	if p.Strict != nil {
		w.Strict = *p.Strict
	}
	w.HomeLib = lib
	if p.Pstack != nil {
		w.Pstack = *p.Pstack
	}
	if home != nil && *home != w.Home {
		w.Home = *home
		// pairings to the old home repo go; new ones are made on demand
		for _, t := range s.tokens {
			if t.Workspace == id && t.Home != "" {
				t.Home = ""
			}
		}
		s.dropOrphansLocked()
	}
	s.dirty = true
	s.saveLocked()
	c := *w
	return &c, nil
}

// dropOrphansLocked removes tokens made by pairing that no token points at
// any more. Tokens the user made by hand in a home repo are never touched.
func (s *Store) dropOrphansLocked() {
	used := map[string]bool{}
	for _, t := range s.tokens {
		if t.Home != "" {
			used[t.Home] = true
		}
	}
	for k, t := range s.tokens {
		if t.Auto && !used[t.ID] {
			delete(s.tokens, k)
		}
	}
}

func (s *Store) DeleteWorkspace(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.ws, id)
	delete(s.gitKeys, id)
	for _, w := range s.ws {
		if w.Home == id {
			w.Home = ""
		}
	}
	gone := map[string]bool{}
	for k, t := range s.tokens {
		if t.Workspace == id {
			gone[t.ID] = true
			delete(s.tokens, k)
		}
	}
	for _, t := range s.tokens {
		if gone[t.Home] {
			t.Home = ""
		}
	}
	s.dropOrphansLocked()
	s.dirty = true
	s.saveLocked()
}

func (s *Store) AddToken(wsID, label string) (*Token, error) {
	if !labelRe.MatchString(label) {
		return nil, errors.New("身份名只能用字母数字 . _ -, 最长 32")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ws[wsID] == nil {
		return nil, errors.New("工作区不存在")
	}
	for _, t := range s.tokens {
		if t.Workspace == wsID && t.Label == label {
			return nil, errors.New("这个工作区已经有叫 " + label + " 的连接")
		}
	}
	t := &Token{ID: randHex(4), Secret: "hx_" + randHex(16), Workspace: wsID, Label: label, Created: time.Now()}
	s.tokens[t.Secret] = t
	s.dirty = true
	s.saveLocked()
	c := *t
	return &c, nil
}

func (s *Store) DeleteToken(id string) *Token {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, t := range s.tokens {
		if t.ID == id {
			delete(s.tokens, k)
			for _, o := range s.tokens {
				if o.Home == id {
					o.Home = ""
				}
			}
			s.dropOrphansLocked()
			s.dirty = true
			s.saveLocked()
			return t
		}
	}
	return nil
}

func (s *Store) TokenByID(id string) (*Token, *Workspace) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, t := range s.tokens {
		if t.ID == id {
			ct := *t
			if w := s.ws[t.Workspace]; w != nil {
				cw := *w
				return &ct, &cw
			}
			return &ct, nil
		}
	}
	return nil, nil
}

func (s *Store) Workspace(id string) *Workspace {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if w := s.ws[id]; w != nil {
		c := *w
		return &c
	}
	return nil
}

// Snapshot returns copies for the admin view.
func (s *Store) Snapshot() ([]Workspace, []Token) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var ws []Workspace
	var ts []Token
	for _, w := range s.ws {
		ws = append(ws, *w)
	}
	for _, t := range s.tokens {
		ts = append(ts, *t)
	}
	sort.Slice(ws, func(i, j int) bool { return ws[i].Created.Before(ws[j].Created) })
	sort.Slice(ts, func(i, j int) bool { return ts[i].Created.Before(ts[j].Created) })
	return ws, ts
}
