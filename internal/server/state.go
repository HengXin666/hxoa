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
}

// TunnelConfig is how hxoad exposes the agent API. The Cloudflare API token
// used for automatic setup is never stored; only the resulting tunnel token.
type TunnelConfig struct {
	Mode     string `json:"mode"`               // off | quick | token | external
	Token    string `json:"token,omitempty"`    // cloudflared tunnel run token
	Hostname string `json:"hostname,omitempty"` // public hostname for token mode
	TunnelID string `json:"tunnel_id,omitempty"`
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
		if s.migrateHomeLibsLocked() {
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

func (s *Store) flushLoop() {
	for range time.Tick(5 * time.Second) {
		s.mu.Lock()
		if s.dirty {
			s.saveLocked()
		}
		s.mu.Unlock()
	}
}

func (s *Store) saveLocked() error {
	tc := s.tunnel
	f := stateFile{Tunnel: &tc}
	if s.update != (UpdateConfig{}) {
		uc := s.update
		f.Update = &uc
	}
	if s.baseline.Cutoff != nil || s.baseline.Locked {
		b := s.baseline
		f.Observe = &b
	}
	for _, w := range s.ws {
		f.Workspaces = append(f.Workspaces, w)
	}
	for _, t := range s.tokens {
		f.Tokens = append(f.Tokens, t)
	}
	for _, a := range s.admins {
		f.Admins = append(f.Admins, a)
	}
	sort.Slice(f.Admins, func(i, j int) bool { return f.Admins[i].Created.Before(f.Admins[j].Created) })
	sort.Slice(f.Workspaces, func(i, j int) bool { return f.Workspaces[i].Created.Before(f.Workspaces[j].Created) })
	sort.Slice(f.Tokens, func(i, j int) bool { return f.Tokens[i].Created.Before(f.Tokens[j].Created) })
	raw, _ := json.MarshalIndent(f, "", "  ")
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	s.dirty = false
	return os.Rename(tmp, s.path)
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
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	st, err := os.Stat(abs)
	if err != nil || !st.IsDir() {
		return nil, errors.New("目录不存在: " + abs)
	}
	if abs == "/" {
		return nil, errors.New("不能把根目录 / 当作工作区")
	}
	if dd, _ := filepath.Abs(filepath.Dir(s.path)); dd == abs || strings.HasPrefix(dd, abs+string(os.PathSeparator)) {
		return nil, errors.New("工作区不能包含 hxoad 的数据目录 " + dd + " (里面有令牌)")
	}
	if name == "" {
		name = filepath.Base(abs)
	}
	if workers && !isGitRepo(abs) {
		return nil, errors.New("workers 需要工作区是 git 仓库")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, w := range s.ws {
		if w.Path == abs {
			return nil, errors.New("这个目录已经是工作区: " + w.Name)
		}
	}
	w := &Workspace{ID: randHex(4), Name: name, Path: abs, Workers: workers, Exec: exec, HomeLib: homeLib, Created: time.Now()}
	s.ws[w.ID] = w
	s.dirty = true
	s.saveLocked()
	return w, nil
}

// WorkspacePatch is a partial update; nil fields stay as they are.
type WorkspacePatch struct {
	Name    *string
	Workers *bool
	Exec    *bool
	Home    *string // "" unpairs
	HomeLib *bool   // register as / turn back from a home library
	Pstack  *PstackLevel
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
	if workers != nil && *workers && !isGitRepo(w.Path) {
		return nil, errors.New("workers 需要工作区是 git 仓库")
	}
	if name != nil && *name != "" {
		w.Name = *name
	}
	if workers != nil {
		w.Workers = *workers
	}
	if exec != nil {
		w.Exec = *exec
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

// HomeToken returns the token paired with t in its workspace's home repo,
// making one with the same name when needed (or adopting a token of that
// name already there). nil when the workspace has no home repo.
func (s *Store) HomeToken(t *Token) (*Token, *Workspace, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur := s.tokenByIDLocked(t.ID)
	if cur == nil {
		return nil, nil, errors.New("令牌不存在")
	}
	w := s.ws[cur.Workspace]
	if w == nil || w.Home == "" || s.ws[w.Home] == nil {
		return nil, nil, nil
	}
	h := s.ws[w.Home]
	if p := s.tokenByIDLocked(cur.Home); p != nil && p.Workspace == h.ID {
		cp, ch := *p, *h
		return &cp, &ch, nil
	}
	var p *Token
	for _, o := range s.tokens {
		if o.Workspace == h.ID && o.Label == cur.Label && !s.pairedElsewhereLocked(o.ID, cur.Workspace) {
			p = o
		}
	}
	if p == nil {
		p = &Token{ID: randHex(4), Secret: "hx_" + randHex(16), Workspace: h.ID, Label: cur.Label, Created: time.Now(), Auto: true}
		s.tokens[p.Secret] = p
	}
	cur.Home = p.ID
	s.dirty = true
	s.saveLocked()
	cp, ch := *p, *h
	return &cp, &ch, nil
}

// pairedElsewhereLocked reports whether a token of another project already
// pairs with home token id, so a second project's same-named connection gets
// its own and the two stay apart in the panel and in observability.
func (s *Store) pairedElsewhereLocked(id, ws string) bool {
	for _, t := range s.tokens {
		if t.Home == id && t.Workspace != ws {
			return true
		}
	}
	return false
}

func (s *Store) tokenByIDLocked(id string) *Token {
	if id == "" {
		return nil
	}
	for _, t := range s.tokens {
		if t.ID == id {
			return t
		}
	}
	return nil
}

func (s *Store) DeleteWorkspace(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.ws, id)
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

func (s *Store) Tunnel() TunnelConfig {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.tunnel
}

func (s *Store) SetTunnel(c TunnelConfig) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tunnel = c
	s.dirty = true
	s.saveLocked()
}

// UpdateConfig returns how the panel updates hxoad.
func (s *Store) UpdateConfig() UpdateConfig {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.update
}

func (s *Store) SetUpdateConfig(c UpdateConfig) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.update = c
	s.dirty = true
	return s.saveLocked()
}

// DataDir is where state, logs and a downloaded cloudflared live.
func (s *Store) DataDir() string { return filepath.Dir(s.path) }

// SetCheck records the last commit gate of a connection.
func (s *Store) SetCheck(id string, c *CheckState) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, tok := range s.tokens {
		if tok.ID == id {
			tok.Check = c
			s.dirty = true
			return
		}
	}
}
